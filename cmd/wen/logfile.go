package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"wen/internal/config"
)

const (
	// logKeepDays 是按天轮转时保留的天数。日志是排障用的，不需要长期归档；
	// 会话与记忆在别处，日志删掉不会伤到数据。
	logKeepDays = 14
	logPrefix   = "wen-"
	logSuffix   = ".log"
)

// logDirFor 是日志目录：<配置目录>/logs。它跟着配置目录走，导出/搬家时一起带走。
func logDirFor(cfg *config.Config) string { return filepath.Join(cfg.BaseDir, "logs") }

func logFileName(day time.Time) string {
	return logPrefix + day.Format("2006-01-02") + logSuffix
}

// dailyLogWriter 按天把日志写进 <配置目录>/logs/wen-YYYY-MM-DD.log。
//
// 不用启动时打开一个文件就写到进程结束：服务可能跨过午夜，那会让第二天的日志
// 继续写进前一天的文件，文件名就成了谎话。写入时顺手看一次日期，跨天就换文件。
type dailyLogWriter struct {
	mu  sync.Mutex
	dir string
	day string
	f   *os.File
}

func newDailyLogWriter(dir string) (*dailyLogWriter, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	w := &dailyLogWriter{dir: dir}
	if err := w.rotateLocked(time.Now()); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *dailyLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	now := time.Now()
	if now.Format("2006-01-02") != w.day {
		if err := w.rotateLocked(now); err != nil {
			return 0, err
		}
	}
	if w.f == nil {
		return 0, os.ErrClosed
	}
	return w.f.Write(p)
}

func (w *dailyLogWriter) rotateLocked(now time.Time) error {
	day := now.Format("2006-01-02")
	if w.f != nil && w.day == day {
		return nil
	}
	if w.f != nil {
		_ = w.f.Close()
		w.f = nil
	}
	path := filepath.Join(w.dir, logFileName(now))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		w.day = ""
		return err
	}
	// 已存在的文件不会被 O_CREATE 的 mode 收窄：升级前留下的 0644 要在这里补一次。
	_ = os.Chmod(path, 0o600)
	w.f, w.day = f, day
	// 轮转时顺手清理过期文件；启动时也走这里，所以不必另找时机。
	pruneOldLogs(w.dir, now)
	return nil
}

func (w *dailyLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// openLogFile 把标准 logger 同时接到终端与按天轮转的文件。
//
// 终端始终保留：从 systemd / docker 里跑的人仍然要能在 journal / docker logs 里
// 看到同一份日志。创建文件失败不阻断启动，由调用方提示一句「只输出到终端」。
func openLogFile(cfg *config.Config) (dir string, closeLog func(), err error) {
	dir = logDirFor(cfg)
	w, err := newDailyLogWriter(dir)
	if err != nil {
		return dir, func() {}, err
	}
	prev := log.Writer()
	log.SetOutput(io.MultiWriter(os.Stderr, w))
	return dir, func() {
		log.SetOutput(prev)
		_ = w.Close()
	}, nil
}

// latestLogFile 返回目录里最近一份按天日志的路径；没有时返回空串。
// 目录由 os.ReadDir 按文件名排序，而文件名里的日期是零填充的，所以最后一条就是最新的。
func latestLogFile(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	latest := ""
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, logPrefix) || !strings.HasSuffix(name, logSuffix) {
			continue
		}
		if _, err := time.Parse("2006-01-02", strings.TrimSuffix(strings.TrimPrefix(name, logPrefix), logSuffix)); err != nil {
			continue
		}
		latest = filepath.Join(dir, name)
	}
	return latest
}

// pruneOldLogs 删掉超过保留期的按天日志。只认 wen-YYYY-MM-DD.log 这一种形状，
// 目录里用户自己放的其他文件一概不碰。
func pruneOldLogs(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	// 保留「今天 + 之前 logKeepDays-1 天」，共 logKeepDays 个日期。按日期字符串比较：
	// 文件名里只有日期，拿带时分秒的 now 去比会把边界那一天误判成过期。
	cutoff := now.AddDate(0, 0, -(logKeepDays - 1)).Format("2006-01-02")
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, logPrefix) || !strings.HasSuffix(name, logSuffix) {
			continue
		}
		day, err := time.Parse("2006-01-02", strings.TrimSuffix(strings.TrimPrefix(name, logPrefix), logSuffix))
		if err != nil || day.Format("2006-01-02") >= cutoff {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}
