package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"wen/internal/agent"
	"wen/internal/i18n"
	"wen/internal/llm"
	"wen/internal/modelcfg"
)

// listModels 返回提供商与模型的全量配置（API Key 只给掩码）。
func (s *Server) listModels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.modelsView(reqLang(r)))
}

// saveModels 整档保存配置：校验通过后落盘，并让当前选中的模型立即生效。
func (s *Server) saveModels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		modelcfg.File
		BaseRevision string `json:"base_revision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	lang := reqLang(r)
	s.changeModels(w, lang, req.BaseRevision, func() error {
		if _, err := s.models.Save(lang, req.File); err != nil {
			return err
		}
		// 单价可能刚被改过：本月已用金额是按旧价算的，重扫一遍让预算与状态立刻
		// 按新价算，而不是等跨月才知道上限的真实位置。
		//
		// 放在应用当前模型之前：新模型可能因为缺 Key 而应用失败（Save 已经成功、价格
		// 也已经落盘），那种情况下预算更不该继续按旧价算——上限看着绰绰有余，实际
		// 早该提醒了。
		if s.usageBudget != nil {
			s.usageBudget.Refresh(time.Now())
		}

		return nil
	})
}

// setCurrentModel 切换当前使用的提供商与模型。
func (s *Server) setCurrentModel(w http.ResponseWriter, r *http.Request) {
	var sel modelcfg.Selection
	if err := json.NewDecoder(r.Body).Decode(&sel); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	lang := reqLang(r)
	s.changeModels(w, lang, "", func() error {
		_, err := s.models.SetCurrent(lang, sel)
		return err
	})
}

// changeModels 只在锁内生成响应快照，网络写入不阻塞下一次切换。
func (s *Server) changeModels(w http.ResponseWriter, lang, baseRevision string, persist func() error) {
	status := http.StatusBadRequest
	view, err := func() (map[string]any, error) {
		s.modelsMu.Lock()
		defer s.modelsMu.Unlock()
		if baseRevision != "" && baseRevision != s.models.Revision() {
			status = http.StatusConflict
			return nil, errors.New(i18n.T(lang, "server.err.models_conflict", "模型配置已在别处修改，已刷新最新配置，请确认后重试"))
		}
		if err := persist(); err != nil {
			return nil, err
		}
		if err := s.applyCurrentModel(lang); err != nil {
			return nil, err
		}
		return s.modelsView(lang), nil
	}()
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// testModel 用极小的一次真实请求验证 base_url / API Key / 模型 id 是否可用。
func (s *Server) testModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		// Ref 是这条提供商在 /api/models 视图里的原始标识：名字按 EqualFold 能对上多家时，
		// 靠它认出要沿用密钥的是哪一家（见 modelcfg.Store.Lookup）。
		Ref      string `json:"ref"`
		Type     string `json:"type"`
		BaseURL  string `json:"base_url"`
		APIKey   string `json:"api_key"`
		Dialect  string `json:"thinking_dialect"`
		Protocol string `json:"protocol"`
		Model    string `json:"model"`
		// PromptCache 未设置按开启算，与 modelcfg.Resolved 的口径一致
		PromptCache *bool `json:"prompt_cache"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Model == "" {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.no_model_to_test", "请先为该提供商添加模型后再测试"))
		return
	}
	// 密钥留空表示沿用已保存的值（界面上只拿得到掩码）；协议同理，
	// 旧页面缓存里没有这一项时按该提供商已保存的协议测试。但接口类型被改过时
	// 不能继承：Responses 协议只属于 openai_compat，改成 Anthropic 后带回来
	// 只会在 llm.New 里变成 400。
	//
	// 沿用哪一家的密钥必须在发请求之前认定：对不上（或只差大小写的好几家都在、
	// 分不清）就直接报错，不拿别人家的密钥去试。
	if p, _, ok, err := s.models.Lookup(reqLang(r), req.Ref, req.Provider, req.Model); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	} else if ok {
		if req.APIKey == "" {
			req.APIKey = p.APIKey
		}
		req.Protocol = inheritTestProtocol(req.Type, p.Type, req.Protocol, p.Protocol)
	}
	if req.APIKey == "" && modelcfg.RequiresKey(req.BaseURL) {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.need_api_key", "请填写 API Key"))
		return
	}

	provider, err := llm.New(llm.Config{
		Type: req.Type, BaseURL: req.BaseURL, APIKey: req.APIKey, Dialect: req.Dialect,
		Protocol:    req.Protocol,
		PromptCache: req.PromptCache == nil || *req.PromptCache,
		Lang:        s.lang,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := llm.Probe(r.Context(), reqLang(r), provider, req.Model); err != nil {
		writeError(w, http.StatusBadRequest, i18n.Tf(reqLang(r), "server.err.probe_failed", "连接失败：%s", err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// inheritTestProtocol 决定连接测试没有显式带协议时要不要沿用已保存值。
// 只在请求仍是 openai_compat、且与保存的接口类型一致时继承；请求显式给了
// 协议就照用，切换接口类型后则保持空串（等同 chat）。
func inheritTestProtocol(reqType, savedType, requested, saved string) string {
	if requested != "" {
		return requested
	}
	if reqType == llm.TypeOpenAICompat && savedType == llm.TypeOpenAICompat {
		return saved
	}
	return ""
}

// applyCurrentModel 将整套路由一次性发布给 Agent。
func (s *Server) applyCurrentModel(lang string) error {
	roles, err := s.models.ResolveRoles(lang)
	if err != nil {
		return err
	}
	primary, helper, bg, err := BuildModelTargets(roles, s.lang)
	if err != nil {
		return err
	}
	s.agent.SetModelRoles(primary, helper, bg)
	return nil
}

// BuildModelTargets 供启动和热切换共用，所有目标使用同一套参数映射。
func BuildModelTargets(roles modelcfg.ResolvedRoles, lang string) ([]agent.ModelTarget, *agent.ModelTarget, *agent.ModelTarget, error) {
	build := func(r *modelcfg.Resolved) (*agent.ModelTarget, error) {
		if r == nil {
			return nil, nil
		}
		provider, err := llm.New(r.LLMConfig(lang))
		if err != nil {
			return nil, err
		}
		return &agent.ModelTarget{
			Provider: provider,
			Options: agent.ModelOptions{
				Model:         r.ModelID,
				Temperature:   r.Temperature,
				MaxTokens:     r.MaxTokens,
				Thinking:      r.Thinking,
				ContextLength: r.ContextLength,
			},
			Label:        r.ProviderName + " / " + r.ModelID,
			ProviderName: r.ProviderName,
		}, nil
	}
	primary := make([]agent.ModelTarget, 0, len(roles.Primary))
	for i := range roles.Primary {
		t, err := build(&roles.Primary[i])
		if err != nil {
			return nil, nil, nil, err
		}
		primary = append(primary, *t)
	}
	helper, err := build(roles.Helper)
	if err != nil {
		return nil, nil, nil, err
	}
	bg, err := build(roles.Background)
	if err != nil {
		return nil, nil, nil, err
	}
	return primary, helper, bg, nil
}

// modelsView 组装响应：api_key 一律不出现，只给掩码与「是否已配置」。
func (s *Server) modelsView(lang string) map[string]any {
	view, revision := s.models.SnapshotWithRevision()
	def := s.models.Defaults()

	providers := make([]map[string]any, 0, len(view.Providers))
	for _, p := range view.Providers {
		models := p.Models
		if models == nil {
			models = []modelcfg.Model{}
		}
		providers = append(providers, map[string]any{
			// ref 是这家提供商在这次视图里的原始标识：界面保存时原样带回，服务端据此
			// 找到被编辑的那一条并沿用密钥。仅靠名字在旧配置里不够——旧版本允许只差
			// 大小写的两家共存，改名后按名字回填会把两家的密钥对调（见 carryOverKeys）。
			"ref":              p.Ref,
			"name":             p.Name,
			"type":             p.Type,
			"base_url":         p.BaseURL,
			"api_key_masked":   modelcfg.MaskKey(p.APIKey),
			"has_api_key":      p.APIKey != "",
			"thinking_dialect": p.Dialect,
			"protocol":         p.Protocol,
			// 三态：true / false / null（未设置，按开启算）。界面据此区分「用户明确关过」
			// 与「从未设置」，后者保存时仍写回 null，免得一次保存就把条目从 config.yaml 接管过来。
			"prompt_cache": p.PromptCache,
			"source":       p.Source,
			"models":       models,
		})
	}
	fallbacks := view.Fallbacks
	if fallbacks == nil {
		fallbacks = []modelcfg.Selection{}
	}
	doc := map[string]any{
		"revision":  revision,
		"providers": providers,
		"current":   view.Current,
		"fallbacks": fallbacks,
		"types":     modelcfg.TypeOptions(lang),
		"dialects":  modelcfg.DialectOptions(lang),
		"protocols": modelcfg.ProtocolOptions(lang),
		// 预置随这一份下发而不是另开一个接口：它只在「添加提供商」那一步用得上，
		// 而那一步之前必然已经取过这份文档，多一次往返换不来什么。
		"presets": modelcfg.PresetOptions(lang, view.Providers),
		"defaults": map[string]any{
			"temperature":    def.Temperature,
			"max_tokens":     def.MaxTokens,
			"thinking":       def.Thinking,
			"context_length": def.ContextLength,
		},
		"thinking_levels": []string{"off", "low", "medium", "high", "xhigh", "max"},
	}
	if view.Helper != nil {
		doc["helper"] = view.Helper
	}
	if view.Background != nil {
		doc["background"] = view.Background
	}
	return doc
}
