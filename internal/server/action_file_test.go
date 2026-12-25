package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"wen/internal/plugin"
)

type uploadReceiverPlugin struct {
	gotFile, gotName, gotToken string
	gotBytes                   []byte
	err                        error
}

func (p *uploadReceiverPlugin) Name() string        { return "uploader" }
func (p *uploadReceiverPlugin) Description() string { return "测试文件上传" }
func (p *uploadReceiverPlugin) Init(plugin.InitContext, map[string]any) error {
	return nil
}
func (p *uploadReceiverPlugin) SystemPrompt() string { return "" }
func (p *uploadReceiverPlugin) Tools() []plugin.Tool { return nil }
func (p *uploadReceiverPlugin) Actions() []plugin.ActionDef {
	return []plugin.ActionDef{{Key: "import", Label: "导入", Accept: ".zip"}}
}
func (p *uploadReceiverPlugin) StartAction(context.Context, string) error { return nil }

func (p *uploadReceiverPlugin) ActionState(string) (plugin.ActionState, error) {
	return plugin.ActionState{Status: plugin.ActionIdle}, nil
}

func (p *uploadReceiverPlugin) StartFileAction(ctx context.Context, key string, r io.Reader, filename string) error {
	if p.err != nil {
		return p.err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	p.gotBytes = data
	p.gotName = filename
	p.gotFile = key
	p.gotToken = plugin.ActionTokenFrom(ctx)
	return nil
}

func newUploadServer(t *testing.T) (*Server, *uploadReceiverPlugin) {
	t.Helper()
	p := &uploadReceiverPlugin{}
	m := plugin.NewManager(plugin.InitContext{}, "")
	if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	m.Resolve()
	return &Server{plugins: m}, p
}

func doUpload(mux *http.ServeMux, filename string, content []byte, withFilePart bool, token string) *httptest.ResponseRecorder {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if withFilePart {
		part, _ := mw.CreateFormFile("file", filename)
		_, _ = part.Write(content)
	} else {
		_ = mw.WriteField("other", "1")
	}
	if token != "" {
		_ = mw.WriteField("token", token)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/plugins/uploader/actions/import/file", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func uploadMux(s *Server) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/plugins/{name}/actions/{key}/file", s.startPluginFileAction)
	return mux
}

func TestPluginFileActionUpload(t *testing.T) {
	s, p := newUploadServer(t)
	mux := uploadMux(s)

	w := doUpload(mux, "demo.zip", []byte("PK\x03\x04payload"), true, "tok-9")
	if w.Code != http.StatusOK {
		t.Fatalf("upload status = %d body=%s", w.Code, w.Body.String())
	}
	if p.gotFile != "import" || p.gotName != "demo.zip" || string(p.gotBytes) != "PK\x03\x04payload" || p.gotToken != "tok-9" {
		t.Fatalf("plugin received wrong payload: %+v", p)
	}

	// 插件拒绝时把原因按 400 返回给浏览器。
	p.err = errors.New("bad zip")
	w = doUpload(mux, "demo.zip", []byte("junk"), true, "")
	if w.Code != http.StatusBadRequest || !bytes.Contains(w.Body.Bytes(), []byte("bad zip")) {
		t.Fatalf("plugin error status=%d body=%s", w.Code, w.Body.String())
	}
	p.err = nil

	// 缺少 file 字段或 multipart 损坏都是 400。
	if w = doUpload(mux, "", nil, false, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("missing file field status=%d", w.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/plugins/uploader/actions/import/file", bytes.NewReader([]byte("raw")))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("non multipart status=%d", w.Code)
	}
}

func TestPluginFileActionUnsupported(t *testing.T) {
	p := &draftPlugin{}
	m := plugin.NewManager(plugin.InitContext{}, "")
	if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	m.Resolve()
	s := &Server{plugins: m}

	body, ct := multipartBody(t)
	req := httptest.NewRequest(http.MethodPost, "/api/plugins/drafty/actions/test/file", body)
	req.Header.Set("Content-Type", ct)
	req.SetPathValue("name", "drafty")
	req.SetPathValue("key", "test")
	w := httptest.NewRecorder()
	s.startPluginFileAction(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("non-FileActionable plugin status=%d", w.Code)
	}

	// 未启用或不存在的插件也一律拒绝
	req2 := httptest.NewRequest(http.MethodPost, "/api/plugins/missing/actions/test/file", nil)
	req2.SetPathValue("name", "missing")
	req2.SetPathValue("key", "test")
	w2 := httptest.NewRecorder()
	s.startPluginFileAction(w2, req2)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("missing plugin status=%d", w2.Code)
	}
}

func multipartBody(t *testing.T) (*bytes.Buffer, string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	part, err := mw.CreateFormFile("file", "a.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("abc"))
	_ = mw.Close()
	return &b, mw.FormDataContentType()
}
