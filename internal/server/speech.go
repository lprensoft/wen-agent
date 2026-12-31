package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"wen/internal/i18n"
	"wen/internal/llm"
	"wen/internal/modelcfg"
)

// 语音服务（TTS / ASR）的 HTTP 接口。与嵌入服务一样独立于聊天提供商整档保存，
// 保存即生效；任何响应都不带明文 api_key。

type speechGroupBody struct {
	Enabled bool   `json:"enabled"`
	Type    string `json:"type"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
	Model   string `json:"model"`
	Voice   string `json:"voice"`
	Text    string `json:"text"`
}

type speechBody struct {
	TTS speechGroupBody `json:"tts"`
	ASR speechGroupBody `json:"asr"`
}

func (b speechBody) speech() modelcfg.Speech {
	return modelcfg.Speech{
		TTS: modelcfg.SpeechTTS{
			Enabled: b.TTS.Enabled, Type: b.TTS.Type, BaseURL: b.TTS.BaseURL,
			APIKey: b.TTS.APIKey, Model: b.TTS.Model, Voice: b.TTS.Voice,
		},
		ASR: modelcfg.SpeechASR{
			Enabled: b.ASR.Enabled, Type: b.ASR.Type, BaseURL: b.ASR.BaseURL,
			APIKey: b.ASR.APIKey, Model: b.ASR.Model,
		},
	}
}

func (s *Server) speechView(lang string) map[string]any {
	sp := s.models.Speech()
	return map[string]any{
		"tts": map[string]any{
			"enabled":        sp.TTS.Enabled,
			"type":           sp.TTS.Type,
			"base_url":       sp.TTS.BaseURL,
			"api_key_masked": modelcfg.MaskKey(sp.TTS.APIKey),
			"has_api_key":    sp.TTS.APIKey != "",
			"model":          sp.TTS.Model,
			"voice":          sp.TTS.Voice,
		},
		"asr": map[string]any{
			"enabled":        sp.ASR.Enabled,
			"type":           sp.ASR.Type,
			"base_url":       sp.ASR.BaseURL,
			"api_key_masked": modelcfg.MaskKey(sp.ASR.APIKey),
			"has_api_key":    sp.ASR.APIKey != "",
			"model":          sp.ASR.Model,
		},
		"types":     modelcfg.TTSTypeOptions(lang),
		"tts_types": modelcfg.TTSTypeOptions(lang),
		"asr_types": modelcfg.ASRTypeOptions(lang),
	}
}

func (s *Server) getSpeech(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.speechView(reqLang(r)))
}

func (s *Server) saveSpeech(w http.ResponseWriter, r *http.Request) {
	var req speechBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if _, err := s.models.SetSpeech(reqLang(r), req.speech()); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.speechView(reqLang(r)))
}

func (s *Server) testSpeechTTS(w http.ResponseWriter, r *http.Request) {
	lang := reqLang(r)
	var req speechBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	saved := s.models.Speech()
	cand := modelcfg.Speech{
		TTS: modelcfg.SpeechTTS{
			Enabled: true, Type: req.TTS.Type, BaseURL: req.TTS.BaseURL,
			APIKey: req.TTS.APIKey, Model: req.TTS.Model, Voice: req.TTS.Voice,
		},
		ASR: saved.ASR,
	}
	cand = modelcfg.InheritSpeechKeys(cand, saved)
	tts := cand.TTS
	if tts.Type == "" {
		tts.Type = llm.SpeechTypeOpenAI
	}
	cand.TTS = tts
	if err := modelcfg.ValidateSpeech(lang, cand); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	syn, err := llm.NewSynthesizer(tts.LLMConfig(lang))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	text := strings.TrimSpace(req.TTS.Text)
	if text == "" {
		text = i18n.T(lang, "server.speech.tts_sample", "你好，这是一条语音合成测试。")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	// 试连与模型探针一致：不入账；丢弃服务端可能附带的 usage。
	audio, _, err := syn.Synthesize(ctx, text)
	if err != nil {
		writeError(w, http.StatusBadRequest, i18n.Tf(lang, "server.err.probe_failed", "连接失败：%s", err.Error()))
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(audio)
}

func (s *Server) testSpeechASR(w http.ResponseWriter, r *http.Request) {
	lang := reqLang(r)
	r.Body = http.MaxBytesReader(w, r.Body, (25<<20)+(1<<20))
	if err := r.ParseMultipartForm(25 << 20); err != nil {
		writeError(w, http.StatusBadRequest, i18n.T(lang, "server.err.speech_bad_multipart", "音频上传解析失败或文件超过大小上限"))
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, i18n.T(lang, "server.err.speech_no_audio", "请上传要测试的语音文件"))
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (25<<20)+1))
	if err != nil || len(data) == 0 || len(data) > 25<<20 {
		writeError(w, http.StatusBadRequest, i18n.T(lang, "server.err.speech_bad_audio_size", "音频为空或超过 25 MB 上限"))
		return
	}

	// 候选配置只从表单字段构造，APIKey 初值必须为空：旧 key 只能经 InheritSpeechKeys
	// 在 base_url 没变时补进来，绝不把已存密钥带去新地址。非密钥字段以表单当前值为准，
	// 显式清空即视为空（type 空串默认 openai_compat）。
	asr := modelcfg.SpeechASR{
		Enabled: true,
		Type:    r.FormValue("type"),
		BaseURL: r.FormValue("base_url"),
		APIKey:  r.FormValue("api_key"),
		Model:   r.FormValue("model"),
	}
	if strings.TrimSpace(asr.Type) == "" {
		asr.Type = llm.SpeechTypeOpenAI
	}
	cand := modelcfg.NormalizeSpeech(modelcfg.Speech{ASR: asr})
	cand = modelcfg.InheritSpeechKeys(cand, s.models.Speech())
	asr = cand.ASR
	if err := modelcfg.ValidateSpeech(lang, modelcfg.Speech{ASR: asr}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tr, err := llm.NewTranscriber(asr.LLMConfig(lang))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	text, _, err := tr.Transcribe(ctx, data, header.Filename)
	if err != nil {
		writeError(w, http.StatusBadRequest, i18n.Tf(lang, "server.err.probe_failed", "连接失败：%s", err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": text})
}
