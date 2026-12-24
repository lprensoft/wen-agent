package modelcfg

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestRolesPersistMergeAndSwitch(t *testing.T) {
	cfg := baseConfig()
	s, path := newStore(t, cfg)
	f := s.Snapshot()
	f.Providers = append(f.Providers, Provider{Name: "other", Type: "openai_compat", BaseURL: "https://example.com", APIKey: "123", Models: []Model{{ID: "small", ContextLength: intp(8192)}, {ID: "large"}}})
	f.Helper = &Selection{Provider: " other ", Model: " small "}
	f.Background = &Selection{Provider: " deepseek ", Model: " deepseek-chat "}
	f.Fallbacks = []Selection{{Provider: "OTHER", Model: "small"}}
	saved, err := s.Save("", f)
	if err != nil {
		t.Fatal(err)
	}
	if f.Helper.Model != " small " || f.Background.Provider != " deepseek " {
		t.Fatal("Save mutated input")
	}
	if got := s.Snapshot().Fallbacks[0].Provider; got != "other" {
		t.Fatalf("noncanonical fallback: %s", got)
	}
	saved.Helper.Model = "bad"
	saved.Background.Model = "bad"
	f.Helper.Provider = "bad"
	f.Background.Provider = "bad"
	roles, err := s.ResolveRoles("")
	if err != nil || len(roles.Primary) != 2 || roles.Helper == nil || roles.Helper.ContextLength != 8192 || roles.Background == nil || *roles.Background != roles.Primary[0] {
		t.Fatalf("resolve roles: %v", err)
	}
	if _, err := s.SetCurrent("", Selection{Provider: "other", Model: "small"}); err != nil {
		t.Fatal(err)
	}
	s, err = NewStore("", path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if h, b := s.StatusRoles(); h != "other / small" || b != "deepseek / deepseek-chat" {
		t.Fatalf("labels: %s %s", h, b)
	}
	if _, err := s.SetCurrent("", *s.Snapshot().Background); err != nil {
		t.Fatal(err)
	}
	for _, dropProvider := range []bool{true, false} {
		f = s.Snapshot()
		if dropProvider {
			f.Providers = f.Providers[1:]
		} else {
			f.Providers[0].Models = f.Providers[0].Models[1:]
		}
		if _, err := s.Save("", f); err == nil || !strings.Contains(err.Error(), "helper") {
			t.Fatalf("dangling role: %v", err)
		}
	}
}

func TestRolesValidateOnLoadAndSave(t *testing.T) {
	for _, role := range []string{"helper", "background"} {
		for _, sel := range []Selection{{Provider: "deepseek", Model: " "}, {Model: "x"}, {Provider: "missing", Model: "x"}, {Provider: "deepseek", Model: "x"}, {Provider: "remote", Model: "x"}} {
			cfg := baseConfig()
			s, path := newStore(t, cfg)
			f := s.Snapshot()
			f.Providers = append(f.Providers, Provider{Name: "remote", Type: "openai_compat", BaseURL: "https://example.com", Models: []Model{{ID: "x"}}})
			if role == "helper" {
				f.Helper = &sel
			} else {
				f.Background = &sel
			}
			if _, err := s.Save("en", f); err == nil || !strings.Contains(err.Error(), role) {
				t.Fatalf("%s %+v: %v", role, sel, err)
			}
			raw, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := NewStore("en", path, cfg); err == nil || !strings.Contains(err.Error(), role) {
				t.Fatalf("load %s %+v: %v", role, sel, err)
			}
		}
	}
}

func TestLegacyAndEmptyRoles(t *testing.T) {
	cfg := baseConfig()
	_, path := newStore(t, cfg)
	if err := os.WriteFile(path, []byte(`{"version":1,"current":{"provider":"deepseek","model":"deepseek-chat"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore("", path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		r, err := s.ResolveRoles("")
		if err != nil || len(r.Primary) != 1 || r.Helper != nil || r.Background != nil {
			t.Fatalf("empty roles: %v", err)
		}
		if h, b := s.StatusRoles(); h != "" || b != "" {
			t.Fatal(h, b)
		}
		f := s.Snapshot()
		f.Helper = &Selection{Model: " "}
		f.Background = &Selection{}
		if _, err := s.Save("", f); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "helper") || strings.Contains(string(raw), "background") {
		t.Fatal("empty roles should be omitted", err)
	}
}

func TestConcurrentModelStatusSnapshot(t *testing.T) {
	s, _ := newStore(t, baseConfig())
	doc := s.Snapshot()
	doc.Providers[0].Models = []Model{{ID: "one", ContextLength: intp(8192), Thinking: strp("low")}, {ID: "two", ContextLength: intp(16384), Thinking: strp("high")}}
	save := func(id string) error {
		sel := Selection{Provider: "deepseek", Model: id}
		doc.Current, doc.Helper, doc.Background = sel, &sel, &sel
		_, err := s.Save("", doc)
		return err
	}
	if err := save("one"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 20; i++ {
			if err := save([]string{"two", "one"}[i%2]); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := 0; i < 200; i++ {
		st := s.StatusSnapshot()
		want := "deepseek / " + st.Model
		if st.Provider != "deepseek" || st.HelperModel != want || st.BackgroundModel != want ||
			!(st.Model == "one" && st.ContextLength == 8192 && st.Thinking == "low" || st.Model == "two" && st.ContextLength == 16384 && st.Thinking == "high") {
			t.Errorf("mixed status: %+v", st)
			break
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSaveProtectsCurrentProviderIdentity(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		noRef, renameSurvivor, changeCurrent bool
	}{
		{name: "with ref"},
		{name: "legacy client", noRef: true},
		{name: "different ref reuses current name", renameSurvivor: true},
		{name: "simultaneous switch", changeCurrent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, path := legacyGreekStore(t)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			doc, rev := s.SnapshotWithRevision()
			first, second := doc.Providers[0], doc.Providers[1]
			if doc.Current.Provider != first.Name || first.Ref == second.Ref {
				t.Fatal("unexpected current provider")
			}
			if tc.noRef {
				second.Ref = ""
			}
			if tc.renameSurvivor {
				second.Name = first.Name
			}
			if tc.changeCurrent {
				doc.Current = Selection{Provider: "deepseek", Model: "deepseek-chat"}
			}
			doc.Providers = append([]Provider{second}, doc.Providers[2:]...)
			if _, err := s.Save("en", doc); err == nil || !strings.Contains(err.Error(), first.Name) || !strings.Contains(err.Error(), "in use") {
				t.Fatalf("expected deletion to be blocked, got %v", err)
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != string(before) || s.Revision() != rev {
				t.Fatal("rejected save changed disk or revision", err)
			}
			if r, err := s.Resolve(""); err != nil || r.ProviderName != first.Name || r.BaseURL != first.BaseURL {
				t.Fatal("rejected save changed active provider", err)
			}
		})
	}
}

func TestSaveAllowsDeletingOtherFoldedProvider(t *testing.T) {
	s, _ := legacyGreekStore(t)
	doc := s.Snapshot()
	first := doc.Providers[0]
	doc.Providers = append(doc.Providers[:1:1], doc.Providers[2:]...)
	if _, err := s.Save("", doc); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Resolve(""); err != nil || r.ProviderName != first.Name || r.BaseURL != first.BaseURL {
		t.Fatal("wrong provider after delete", err)
	}
}
