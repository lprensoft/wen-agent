package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"wen/internal/agent"
	"wen/internal/config"
	"wen/internal/llm"
	"wen/internal/modelcfg"
	"wen/internal/plugin"
	"wen/internal/session"
	"wen/internal/usage"
)

// modelsDocJSON 造一份模型配置：p1/mA 的单价由参数给，p2/mB 固定 1/2 且没有 API Key
// （用来覆盖 applyCurrentModel 失败的那条路径）。current 由调用方指定。
func modelsDocJSON(input, output float64, provider, model string) string {
	return fmt.Sprintf(`{
  "version": 1,
  "providers": [
    {
      "name": "p1",
      "type": "openai_compat",
      "base_url": "https://api.example.com",
      "api_key": "sk-test",
      "models": [{"id": "mA", "price": {"currency": "CNY", "input": %g, "output": %g}}]
    },
    {
      "name": "p2",
      "type": "openai_compat",
      "base_url": "https://api2.example.com",
      "models": [{"id": "mB", "price": {"currency": "CNY", "input": 1, "output": 2}}]
    }
  ],
  "current": {"provider": %q, "model": %q}
}`, input, output, provider, model)
}

// saveModelsTestServer 造一台能保存模型配置的 Server：临时 models.json、一条本月
// 账单（p1/mA 一百万输入 token）、按它价格算的预算，以及 applyCurrentModel 需要的 Agent。
func saveModelsTestServer(t *testing.T, doc string) *Server {
	t.Helper()
	return saveModelsTestServerAt(t, filepath.Join(t.TempDir(), "models.json"), doc)
}

func saveModelsTestServerAt(t *testing.T, modelsPath, doc string) *Server {
	t.Helper()
	dir := filepath.Dir(modelsPath)
	if err := os.WriteFile(modelsPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	models, err := modelcfg.NewStore("", modelsPath, &config.Config{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	ledger, err := usage.Open(filepath.Join(dir, "usage"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(usage.Entry{TS: time.Now(), Kind: usage.KindTurn,
		Provider: "p1", Model: "mA", Prompt: 1_000_000}); err != nil {
		t.Fatal(err)
	}
	budget := usage.NewBudget(usage.DefaultSettings(), ledger, models.Price, time.Now())

	provider, err := llm.New(llm.Config{
		Type: llm.TypeOpenAICompat, BaseURL: "https://api.example.com", APIKey: "sk-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.New(provider, plugin.NewManager(plugin.InitContext{}, ""), store, agent.Options{Model: "mA"})
	return &Server{agent: ag, store: store, models: models, usage: ledger, usageBudget: budget}
}

func TestModelsAndStatusOptionalRoles(t *testing.T) {
	s := saveModelsTestServer(t, modelsDocJSON(1, 2, "p1", "mA"))
	s.plugins = plugin.NewManager(plugin.InitContext{}, "")
	for _, enabled := range []bool{true, false} {
		doc := s.models.Snapshot()
		if enabled {
			doc.Helper = &doc.Current
			doc.Background = &doc.Current
		} else {
			doc.Helper = nil
			doc.Background = nil
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		s.saveModels(w, httptest.NewRequest(http.MethodPut, "/api/models", bytes.NewReader(raw)))
		if w.Code != http.StatusOK {
			t.Fatal(w.Body.String())
		}
		var view map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		w = httptest.NewRecorder()
		s.status(w, httptest.NewRequest(http.MethodGet, "/api/status", nil))
		var status map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"helper", "background"} {
			label, ok := status[key+"_model"]
			if (view[key] != nil) != enabled || ok != enabled || enabled && label != "p1 / mA" {
				t.Fatalf("%s: view=%s label=%v", key, view[key], label)
			}
		}
	}
}

// closeTo 比较金额：单价是浮点数，千万分之一以下的差都是浮点噪声。
func closeTo(got, want float64) bool { return math.Abs(got-want) < 1e-6 }

// 保存模型后预算要按新价重扫：本月已花金额是按旧价算的，不重扫就得等跨月才发现
// 上限的真实位置。
func TestSaveModelsRefreshesBudget(t *testing.T) {
	s := saveModelsTestServer(t, modelsDocJSON(1, 2, "p1", "mA"))
	now := time.Now()
	if st := s.usageBudget.Status(now); !closeTo(st.SpentCost, 1) {
		t.Fatalf("初始金额应按 1/百万算成 1.00: %+v", st)
	}

	rec := httptest.NewRecorder()
	s.saveModels(rec, httptest.NewRequest(http.MethodPut, "/api/models",
		strings.NewReader(modelsDocJSON(2, 4, "p1", "mA"))))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if st := s.usageBudget.Status(now); !closeTo(st.SpentCost, 2) {
		t.Fatalf("单价翻倍后预算应按新价算成 2.00: %+v", st)
	}
}

// 脱敏视图 → 改名 → 整档保存的往返：两家旧配置的重名提供商（Ζευς / ΖΕΥΣ）密钥
// 必须各回各家。界面只拿得到掩码（api_key 留空），服务端靠视图下发的 ref 认出
// 被编辑的那一条；少了 ref 就会按名字 EqualFold 配对，第一家的密钥被清空、第二家
// 反而被写入第一家的密钥，凭据可能发往另一家的地址。
func TestSaveModelsMaskedRoundTripKeepsKeys(t *testing.T) {
	s := saveModelsTestServer(t, legacyGreekModelsDoc)

	// 与 GET /api/models 同形：只有掩码，没有明文密钥。
	raw, err := json.Marshal(s.modelsView(""))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Providers []struct {
			Ref         string           `json:"ref"`
			Name        string           `json:"name"`
			Type        string           `json:"type"`
			BaseURL     string           `json:"base_url"`
			APIKey      string           `json:"api_key"`
			Dialect     string           `json:"thinking_dialect"`
			Protocol    string           `json:"protocol"`
			PromptCache *bool            `json:"prompt_cache"`
			Models      []modelcfg.Model `json:"models"`
		} `json:"providers"`
		Current   modelcfg.Selection   `json:"current"`
		Fallbacks []modelcfg.Selection `json:"fallbacks"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Providers) != 2 {
		t.Fatalf("providers = %d", len(payload.Providers))
	}
	for i := range payload.Providers {
		if payload.Providers[i].Ref == "" {
			t.Fatalf("视图应下发 ref，界面才能把条目认回来: %+v", payload.Providers[i])
		}
		payload.Providers[i].APIKey = "" // 界面留空 = 沿用旧值
	}
	payload.Providers[0].Name = "Zeus"
	payload.Current.Provider = "Zeus"

	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.saveModels(rec, httptest.NewRequest(http.MethodPut, "/api/models", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	keys := map[string]string{}
	for _, p := range s.models.Snapshot().Providers {
		keys[p.Name] = p.APIKey
	}
	if keys["Zeus"] != "sk-a" || keys["ΖΕΥΣ"] != "sk-b" {
		t.Fatalf("改名保存后密钥应对应原来的条目: %+v", keys)
	}

	// 同一份请求重试（首次成功但响应丢了）：旧 ref 已对不上，必须拒绝，磁盘上的
	// 密钥原样保留。
	rec = httptest.NewRecorder()
	s.saveModels(rec, httptest.NewRequest(http.MethodPut, "/api/models", bytes.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("重试失效的 ref 应被拒绝: status = %d, body = %s", rec.Code, rec.Body.String())
	}
	for _, p := range s.models.Snapshot().Providers {
		if p.APIKey == "" {
			t.Fatalf("被拒绝的重试清掉了 %q 的密钥", p.Name)
		}
	}
}

// 测试连接沿用已保存的密钥时同样只认 ref：旧配置里两家只差大小写、模型 ID 相同，
// 只按名字找会取到第一家的密钥发往第二家的地址。分不清（不带 ref）或对不上时，
// 一个请求都不能发出去。
func TestTestModelPicksSavedKeyByRef(t *testing.T) {
	var (
		mu   sync.Mutex
		auth string
		hits int
	)
	held := saveModelsTestServer(t, legacyGreekModelsDoc)
	second := held.models.Snapshot().Providers[1].Ref

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth, hits = r.Header.Get("Authorization"), hits+1
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
	}))
	defer target.Close()

	post := func(ref string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]any{
			"provider": "ΖΕΥΣ", "ref": ref, "type": llm.TypeOpenAICompat,
			"base_url": target.URL, "model": "m",
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		held.testModel(rec, httptest.NewRequest(http.MethodPost, "/api/models/test", bytes.NewReader(body)))
		return rec
	}

	for _, ref := range []string{"", "gone"} {
		if rec := post(ref); rec.Code != http.StatusBadRequest {
			t.Fatalf("ref=%q 应在发请求前被拒绝: status = %d, body = %s", ref, rec.Code, rec.Body.String())
		}
	}
	mu.Lock()
	before := hits
	mu.Unlock()
	if before != 0 {
		t.Fatalf("身份没认定就发出了 %d 个请求", before)
	}

	if rec := post(second); rec.Code != http.StatusOK {
		t.Fatalf("带第二家的 ref 应通过: status = %d, body = %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != before+1 || auth != "Bearer sk-b" {
		t.Fatalf("应带着第二家自己的密钥发一次请求: hits = %d, auth = %q", hits, auth)
	}
}

const legacyGreekModelsDoc = `{
  "version": 1,
  "providers": [
    {"name":"Ζευς","type":"openai_compat","base_url":"https://a.example.com","api_key":"sk-a",
     "models":[{"id":"m"}]},
    {"name":"ΖΕΥΣ","type":"openai_compat","base_url":"https://b.example.com","api_key":"sk-b",
     "models":[{"id":"m"}]}
  ],
  "current": {"provider":"Ζευς","model":"m"}
}`

// 新模型因为缺 API Key 应用失败时，价格也已经落盘了：预算更不该继续按旧价算，
// 否则上限看着绰绰有余、实际早该提醒。重扫因此必须排在 applyCurrentModel 之前。
func TestSaveModelsRefreshesBudgetWhenApplyFails(t *testing.T) {
	s := saveModelsTestServer(t, modelsDocJSON(1, 2, "p1", "mA"))
	now := time.Now()

	// 新当前模型落在没有密钥的 p2 上：Save 成功，applyCurrentModel 必然失败。
	rec := httptest.NewRecorder()
	s.saveModels(rec, httptest.NewRequest(http.MethodPut, "/api/models",
		strings.NewReader(modelsDocJSON(2, 4, "p2", "mB"))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺 Key 应让应用失败: status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if st := s.usageBudget.Status(now); !closeTo(st.SpentCost, 2) {
		t.Fatalf("应用失败时预算也应按新价重扫: %+v", st)
	}
}

func TestModelsRevisionRejectsStaleDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	s := saveModelsTestServerAt(t, path, modelsDocJSON(1, 2, "p1", "mA"))
	request := func(handler http.HandlerFunc, method, url string, body any, want int) map[string]any {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest(method, url, bytes.NewReader(raw)))
		if w.Code != want {
			t.Fatalf("%s: status %d, want %d", url, w.Code, want)
		}
		var resp map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	get := func() map[string]any { return request(s.listModels, http.MethodGet, "/api/models", nil, 200) }
	a, b := get(), get()
	rev, ok := a["revision"].(string)
	if !ok || rev == "" || rev != b["revision"] || rev != s.models.Revision() {
		t.Fatal("missing or unstable revision")
	}
	a["base_revision"], a["helper"] = rev, a["current"]
	saved := request(s.saveModels, http.MethodPut, "/api/models", a, 200)
	if saved["revision"] == rev || saved["revision"] != s.models.Revision() {
		t.Fatal("missing new revision on save")
	}
	b["base_revision"], b["background"] = rev, b["current"]
	for lang, part := range map[string]string{"zh": "已在别处修改", "en": "changed elsewhere"} {
		resp := request(s.saveModels, http.MethodPut, "/api/models?lang="+lang, b, http.StatusConflict)
		if msg, ok := resp["error"].(string); !ok || !strings.Contains(msg, part) {
			t.Fatalf("conflict in %s: %v", lang, msg)
		}
	}
	disk, err := modelcfg.NewStore("", path, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if h, bg := disk.StatusRoles(); h != "p1 / mA" || bg != "" || s.models.Revision() != saved["revision"] || s.models.StatusSnapshot() != disk.StatusSnapshot() {
		t.Fatal("stale save overwrote newer roles or advanced revision")
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("revision")) {
		t.Fatal("revision must stay out of models.json", err)
	}
	switched := request(s.setCurrentModel, http.MethodPut, "/api/models/current", a["current"], 200)
	if switched["revision"] == saved["revision"] || switched["revision"] != s.models.Revision() {
		t.Fatal("missing new revision on switch")
	}
	saved["base_revision"] = saved["revision"]
	request(s.saveModels, http.MethodPut, "/api/models", saved, http.StatusConflict)
	for _, explicit := range []bool{true, false} {
		doc := get()
		if explicit {
			doc["base_revision"] = ""
		}
		doc["background"] = doc["current"]
		got := request(s.saveModels, http.MethodPut, "/api/models", doc, 200)
		if got["background"] == nil || got["helper"] == nil {
			t.Fatal("unversioned save lost a role")
		}
	}
}

func TestConcurrentSaveAndSwitchPublishMatchingModels(t *testing.T) {
	// 让模型回显请求中的模型 ID，直接验证实际发出的请求。
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", req.Model)
	}))
	defer endpoint.Close()

	sel := func(id string) modelcfg.Selection { return modelcfg.Selection{Provider: "p1", Model: id} }
	document := func(i int) modelcfg.File {
		helper, bg := sel("small"), sel("tools")
		if i%2 != 0 {
			helper, bg = bg, helper
		}
		return modelcfg.File{
			Version: 1, Current: sel("mA"), Helper: &helper, Background: &bg,
			Providers: []modelcfg.Provider{{
				Name: "p1", Type: "openai_compat", BaseURL: endpoint.URL,
				Models: []modelcfg.Model{
					{ID: "mA", Price: &usage.Price{Currency: "CNY", Input: float64(i + 1), Output: 2}},
					{ID: "mB"}, {ID: "small"}, {ID: "tools"},
				},
			}},
		}
	}
	path := filepath.Join(t.TempDir(), "models.json")
	initial, err := json.Marshal(document(0))
	if err != nil {
		t.Fatal(err)
	}
	// 使用同一个 Store 供保存、应用和预算查价。账本中 p1/mA 恰有一百万输入 token。
	s := saveModelsTestServerAt(t, path, string(initial))
	s.agent.SetUsageBudget(s.usageBudget)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		doc := document(i/2 + 1)
		var payload any = doc
		handler, url, want := s.saveModels, "/api/models", doc.Current
		saving := i%2 == 0
		if !saving {
			want = sel("mB")
			payload, handler, url = want, s.setCurrentModel, "/api/models/current"
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			w := httptest.NewRecorder()
			handler(w, httptest.NewRequest(http.MethodPut, url, bytes.NewReader(raw)))
			var got modelcfg.File
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Current != want || got.Helper == nil || got.Background == nil {
				t.Errorf("inconsistent response for %s: %d %+v", url, w.Code, got.Current)
				return
			}
			if saving && (*got.Helper != *doc.Helper || *got.Background != *doc.Background || !reflect.DeepEqual(got.Providers[0].Models[0].Price, doc.Providers[0].Models[0].Price)) {
				t.Error("response includes another save's roles or price")
			}
		}()
	}
	close(start)
	wg.Wait()

	disk, err := modelcfg.NewStore("", path, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(disk.Snapshot(), s.models.Snapshot()) {
		t.Fatal("in-memory models differ from disk")
	}
	roles, err := disk.ResolveRoles("")
	if err != nil || roles.Helper == nil || roles.Background == nil {
		t.Fatalf("incomplete disk roles: %v", err)
	}
	price, ok := disk.Price("p1", "mA")
	budget := s.agent.BudgetStatus(time.Now())
	if !ok || price.Input <= 1 || budget == nil || !closeTo(budget.SpentCost, price.Input) {
		t.Fatalf("price=%v budget=%+v", price, budget)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, tc := range []struct{ name, want string }{
		{"primary", roles.Primary[0].ModelID}, {"helper", roles.Helper.ModelID}, {"background", roles.Background.ModelID},
	} {
		var got string
		var err error
		if tc.name == "helper" {
			got, err = s.agent.Complete(ctx, "check")
		} else {
			meta, createErr := s.store.Create()
			if createErr != nil {
				t.Fatal(createErr)
			}
			turnCtx := ctx
			if tc.name == "primary" {
				turnCtx = plugin.WithInteractive(ctx)
			}
			got, err = s.agent.RunTurn(turnCtx, meta.ID, "check")
		}
		if err != nil || got != tc.want {
			t.Errorf("%s request used %q, want %q: %v", tc.name, got, tc.want, err)
		}
	}
}
