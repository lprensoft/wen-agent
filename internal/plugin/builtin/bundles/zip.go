package bundles

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"wen/internal/i18n"
	"wen/internal/plugin"
)

// 上传压缩包字节数上限与签名更新下载上限（64 MiB）对齐。解包后的总量与文件数上限
// 仍由 agentplugin.unzip 再兜一层。声明为 var 便于测试把阈值调小验证边界。
var maxUploadZipBytes int64 = 64 << 20

var _ plugin.FileActionable = (*Plugin)(nil)

// StartFileAction 接收浏览器上传的 .zip 包：先把流同步落到临时文件（HTTP 返回后流即关闭），
// 再在后台复用路径安装的安装与握手流程，结束后清理临时目录。
func (p *Plugin) StartFileAction(_ context.Context, key string, r io.Reader, filename string) error {
	lang := p.langOf()
	if key != actionInstallZip {
		return plugin.UnknownAction(lang, key)
	}
	if strings.TrimSpace(filename) != "" && !strings.EqualFold(filepath.Ext(filename), ".zip") {
		return p.fail(key, errors.New(i18n.T(lang, "plugin.bundles.err.zip_only", "请上传 .zip 后缀的插件包文件")))
	}
	seq, err := p.begin(plugin.ActionState{Status: plugin.ActionPending,
		Message: i18n.T(lang, "plugin.bundles.step.uploading", "正在接收上传的插件包 …")})
	if err != nil {
		return err
	}

	fail := func(err error) error {
		p.finish(seq, plugin.ActionState{Status: plugin.ActionError, Message: err.Error()})
		return err
	}

	tmpDir, err := os.MkdirTemp("", "wen-bundle-upload-")
	if err != nil {
		return fail(err)
	}
	tmpPath := filepath.Join(tmpDir, "upload.zip")
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		os.RemoveAll(tmpDir)
		return fail(err)
	}
	n, copyErr := io.Copy(f, io.LimitReader(r, maxUploadZipBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		os.RemoveAll(tmpDir)
		return fail(copyErr)
	}
	if closeErr != nil {
		os.RemoveAll(tmpDir)
		return fail(closeErr)
	}
	if n == 0 {
		os.RemoveAll(tmpDir)
		return fail(errors.New(i18n.T(lang, "plugin.bundles.err.empty_upload", "上传的文件是空的，没有可安装的插件包")))
	}
	if n > maxUploadZipBytes {
		os.RemoveAll(tmpDir)
		return fail(errors.New(i18n.Tf(lang, "plugin.bundles.err.upload_too_big", "上传的压缩包超过大小上限（最大 %d 字节），已拒绝。", maxUploadZipBytes)))
	}

	shownName := strings.TrimSpace(filename)
	if shownName == "" {
		shownName = "upload.zip"
	}
	p.finish(seq, plugin.ActionState{Status: plugin.ActionPending,
		Message: i18n.Tf(lang, "plugin.bundles.step.installing", "正在安装 %s …", shownName)})
	go func() {
		defer os.RemoveAll(tmpDir)
		p.runInstall(seq, lang, tmpPath)
	}()
	return nil
}

func (p *Plugin) runUninstall(seq uint64, lang, name string) {
	if err := p.store.Remove(name); err != nil {
		p.finish(seq, plugin.ActionState{Status: plugin.ActionError, Message: err.Error()})
		return
	}
	p.finish(seq, plugin.ActionState{Status: plugin.ActionDone,
		Message: i18n.Tf(lang, "plugin.bundles.uninstall.done", "已卸载 %s。它的数据目录（PLUGIN_DATA）和开关状态已保留；重启服务后才会从插件列表消失。", name)})
}
