// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/apikeys"
	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/livecfg"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/providers"
)

// routeRig 国内版目录 glm-5.2、国际版目录 gpt-5.5，开跨域合池（目录外的名字走国内版），带一组路由规则。
func routeRig(t *testing.T, globalEnabled bool, routes ...livecfg.ModelRoute) (*Handler, *crossRealmUpstream) {
	t.Helper()
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)
	cu := &crossRealmUpstream{}
	up := cu.client(t, []string{"glm-5.2"}, []string{"gpt-5.5"})
	cn := &auth.Auth{UID: "cn1", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	gl := &auth.Auth{UID: "g1", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	h := NewHandler(Config{
		Pool: testPoolWith(cn, gl), Upstream: up, GlobalEnabled: globalEnabled,
		Live: livecfg.New(livecfg.Snapshot{CrossRealm: livecfg.CrossRealmMerge, ModelRoutes: routes}),
	})
	return h, cu
}

var testRoutes = []livecfg.ModelRoute{
	{Match: "claude-*haiku*", Target: "global:gpt-5.5"},
	{Match: "claude-*", Target: "glm-5.2"},
	{Match: "gpt-*", Target: "glm-5.2"}, // 目录里有的 gpt-5.5 不该被它改
	{Match: "codex-mini*", Target: "typo-model"},
	{Match: "typo*", Target: "glm-5.2"}, // 入口路由过的名字不再路由第二遍
}

func TestRouteToProviderWithoutWorkBuddyAccounts(t *testing.T) {
	h, _ := routeRig(t, false, livecfg.ModelRoute{Match: "claude-*", Target: "qoder:cn:model"})
	h.cfg.Pool = pool.New("")
	m, err := providers.Open("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Import(context.Background(), providers.AccountInput{Target: "qoder:cn", Credential: providers.Credential{UID: "fixture", AccessToken: "fixture", UserType: "teams"}}); err != nil {
		t.Fatal(err)
	}
	h.cfg.Providers = m
	got, changed := h.routeModel(context.Background(), "claude-sonnet")
	if !changed || got != "qoder:cn:model" {
		t.Fatal("只有新平台账号时路由失效", got, changed)
	}
	if got, changed := h.routeModel(context.Background(), "qoder:global:claude-sonnet"); changed || got != "qoder:global:claude-sonnet" {
		t.Fatal("明确指定的产品地区被改写")
	}
}

// TestRouteChat /v1/chat/completions：目录外的名字按第一条匹配的规则改写，目录里有的、带前缀的不动。
func TestRouteChat(t *testing.T) {
	h, cu := routeRig(t, true, testRoutes...)
	cases := []struct{ model, wantModel, wantHost string }{
		{"glm-5.2", "glm-5.2", "cn.fake"},
		{"gpt-5.5", "gpt-5.5", "global.fake"},
		{"CLAUDE-HAIKU-4-5", "gpt-5.5", "global.fake"},
		{"claude-sonnet-4-5", "glm-5.2", "cn.fake"},
		{"gpt-9", "glm-5.2", "cn.fake"},
		{"cn:claude-x", "claude-x", "cn.fake"},
		{"qwen-max", "qwen-max", "cn.fake"},
		{"codex-mini-latest", "typo-model", "cn.fake"},
	}
	for _, c := range cases {
		body := `{"model":"` + c.model + `","messages":[{"role":"user","content":"hi"}],"stream":true}`
		rec := post(h, "/v1/chat/completions", body)
		if rec.Code != 200 {
			t.Fatalf("%s: code=%d body=%s", c.model, rec.Code, rec.Body)
		}
		if got, host := cu.lastModel(), cu.lastChat(); got != c.wantModel || host != c.wantHost {
			t.Errorf("%s: 上游收到 %s@%s want %s@%s", c.model, got, host, c.wantModel, c.wantHost)
		}
	}
}

// TestRouteBridge Claude Code / Codex 入口：先路由再查目录；目标写错时指出是哪条规则。
func TestRouteBridge(t *testing.T) {
	h, cu := routeRig(t, true, testRoutes...)
	claude := func(model string) string {
		return strings.Replace(strings.Replace(claudeBody, "%s", "false", 1), `"glm-5.2"`, `"`+model+`"`, 1)
	}
	if rec := post(h, "/v1/messages", claude("claude-opus-4-1")); rec.Code != 200 || cu.lastModel() != "glm-5.2" {
		t.Errorf("messages：code=%d 上游收到 %s body=%s", rec.Code, cu.lastModel(), rec.Body)
	}
	if rec := post(h, "/v1/responses", strings.Replace(codexBody, `"glm-5.2"`, `"gpt-9"`, 1)); rec.Code != 200 || cu.lastModel() != "glm-5.2" {
		t.Errorf("responses：code=%d 上游收到 %s body=%s", rec.Code, cu.lastModel(), rec.Body)
	}
	before := len(cu.chats)
	rec := post(h, "/v1/messages", claude("codex-mini-latest"))
	typ, msg := anthropicErr(t, rec)
	if rec.Code != 404 || typ != "not_found_error" || !strings.Contains(msg, "model route codex-mini-latest -> typo-model") {
		t.Errorf("目标写错：code=%d type=%s msg=%s", rec.Code, typ, msg)
	}
	if len(cu.chats) != before {
		t.Error("目标写错的请求不该打上游")
	}
}

func TestRouteModelSkips(t *testing.T) {
	ctx := context.Background()

	h, _ := routeRig(t, true)
	if got, ok := h.routeModel(ctx, "claude-x"); ok || got != "claude-x" {
		t.Errorf("没有规则：%s %v", got, ok)
	}

	h, _ = routeRig(t, true, livecfg.ModelRoute{Match: "*", Target: "glm-5.2"})
	if _, ok := h.routeModel(ctx, ""); ok {
		t.Error("空模型名不该路由")
	}
	if got, ok := h.routeModel(context.WithValue(ctx, routedKey{}, true), "claude-x"); ok || got != "claude-x" {
		t.Errorf("入口已路由过：%s %v", got, ok)
	}
	if got, ok := h.routeModel(ctx, "global:claude-x"); ok || got != "global:claude-x" {
		t.Errorf("带前缀：%s %v", got, ok)
	}

	// 国际版没启用：国际版目录不算，只在国际版有的名字也会被规则改写
	h, _ = routeRig(t, false, livecfg.ModelRoute{Match: "*", Target: "glm-5.2"})
	if got, ok := h.routeModel(ctx, "gpt-5.5"); !ok || got != "glm-5.2" {
		t.Errorf("国际版未启用：%s %v", got, ok)
	}

	// 没有上游客户端：不路由
	nh := NewHandler(Config{Pool: testPoolWith(), Live: livecfg.New(livecfg.Snapshot{ModelRoutes: []livecfg.ModelRoute{{Match: "*", Target: "x"}}})})
	if _, ok := nh.routeModel(ctx, "claude-x"); ok {
		t.Error("没有上游时不该路由")
	}
}

// TestRouteCatalogUnavailable 国内版目录拉不到时判断不了名字在不在目录里，不路由，原样交给上游。
func TestRouteCatalogUnavailable(t *testing.T) {
	resetModelsCache(t)
	up := newFakeUpstream(t, func(string) (int, string, bool) { return 200, sseOK, true })
	h := NewHandler(Config{
		Pool:     testPoolWith(), // 池里没号：拉不到目录
		Upstream: up,
		Live:     livecfg.New(livecfg.Snapshot{ModelRoutes: []livecfg.ModelRoute{{Match: "*", Target: "glm-5.2"}}}),
	})
	if got, ok := h.routeModel(context.Background(), "claude-x"); ok || got != "claude-x" {
		t.Errorf("目录拉不到：%s %v", got, ok)
	}
	m, err := providers.Open("", nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.Import(t.Context(), providers.AccountInput{Target: "qoder:cn", Credential: providers.Credential{UID: "fixture", AccessToken: "fixture", UserType: "teams"}})
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.Providers = m
	h.cfg.Pool.Add(&auth.Auth{UID: "fixture-cn", AccessToken: "fixture", ExpiresAt: 9999999999})
	for _, disabled := range []bool{false, true} {
		if err := m.Update(id, providers.AccountInput{Disabled: disabled}, false); err != nil {
			t.Fatal(err)
		}
		if got, changed := h.routeModel(t.Context(), "claude-x"); changed || got != "claude-x" {
			t.Fatalf("混合部署目录未知时被兜底规则改写: %s", got)
		}
	}

}

func TestClaudeCodeSearchResolvesUnsupportedAlias(t *testing.T) {
	for _, target := range []string{"traecode:cn:model", "qoder:global:model"} {
		h, _ := routeRig(t, false, livecfg.ModelRoute{Match: "alias-*", Target: target})
		keys, err := apikeys.Open("")
		if err != nil {
			t.Fatal(err)
		}
		h.cfg.Keys = keys
		key := createKey(t, keys, apikeys.Input{Name: "搜索测试", Enabled: true, AllowedTargets: []string{"workbuddy:cn", strings.TrimSuffix(target, ":model")}})
		resp := post(h, "/v1/messages", strings.Replace(claudeCodeSearchBody, "glm-5.2", "alias-search", 1), "Authorization", "Bearer "+key.Secret)
		if resp.Code != 400 || !strings.Contains(resp.Body.String(), "该上游不提供网关联网搜索") {
			t.Fatalf("模型别名错误转入搜索: %d %s", resp.Code, resp.Body.String())
		}
	}
}

// TestRouteOverrideCatalogAndModelsList override_catalog 规则把已在目录中的裸名强制路由到指定渠道，
// 显式渠道前缀仍优先；精确路由名在目标可见时透出到 /v1/models（附带 routed_to），通配路由不透出。
func TestRouteOverrideCatalogAndModelsList(t *testing.T) {
	h, cu := routeRig(t, true,
		livecfg.ModelRoute{Match: "glm-*", Target: "global:gpt-5.5", OverrideCatalog: true},
		livecfg.ModelRoute{Match: "my-gpt", Target: "global:gpt-5.5"},
		livecfg.ModelRoute{Match: "alias-*", Target: "glm-5.2"},
	)

	// 1. 裸名 glm-5.2 原本在 cn 目录，因 override_catalog=true 强制走 global:gpt-5.5（三个入口一致）。
	chatBody := `{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}],"stream":true}`
	if rec := post(h, "/v1/chat/completions", chatBody); rec.Code != 200 || cu.lastModel() != "gpt-5.5" || cu.lastChat() != "global.fake" {
		t.Fatalf("chat override: code=%d got=%s@%s body=%s", rec.Code, cu.lastModel(), cu.lastChat(), rec.Body)
	}
	msgBody := strings.Replace(claudeBody, "%s", "false", 1)
	if rec := post(h, "/v1/messages", msgBody); rec.Code != 200 || cu.lastModel() != "gpt-5.5" || cu.lastChat() != "global.fake" {
		t.Fatalf("messages override: code=%d got=%s@%s body=%s", rec.Code, cu.lastModel(), cu.lastChat(), rec.Body)
	}
	if rec := post(h, "/v1/responses", codexBody); rec.Code != 200 || cu.lastModel() != "gpt-5.5" || cu.lastChat() != "global.fake" {
		t.Fatalf("responses override: code=%d got=%s@%s body=%s", rec.Code, cu.lastModel(), cu.lastChat(), rec.Body)
	}

	// 2. 显式渠道前缀 cn:glm-5.2 不被覆盖，仍走国内版。
	explicitBody := `{"model":"cn:glm-5.2","messages":[{"role":"user","content":"hi"}],"stream":true}`
	if rec := post(h, "/v1/chat/completions", explicitBody); rec.Code != 200 || cu.lastModel() != "glm-5.2" || cu.lastChat() != "cn.fake" {
		t.Fatalf("显式前缀被改写: code=%d got=%s@%s body=%s", rec.Code, cu.lastModel(), cu.lastChat(), rec.Body)
	}

	// 3. /v1/models 透出精确路由名 my-gpt（带 routed_to），不透出通配路由 alias-*。
	listModels := func(secret string) map[string]map[string]any {
		t.Helper()
		req := httptest.NewRequest("GET", "/v1/models", nil)
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("/v1/models code=%d body=%s", rec.Code, rec.Body)
		}
		var out struct {
			Data []map[string]any `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		byID := make(map[string]map[string]any, len(out.Data))
		for _, m := range out.Data {
			byID[m["id"].(string)] = m
		}
		return byID
	}
	all := listModels("")
	if m, ok := all["my-gpt"]; !ok || m["routed_to"] != "global:gpt-5.5" {
		t.Fatalf("精确路由 my-gpt 未透出或缺 routed_to: %v", all["my-gpt"])
	}
	if _, ok := all["alias-*"]; ok {
		t.Fatal("通配路由不应透出到 /v1/models")
	}

	// 4. 仅允许 workbuddy:cn 的客户端密钥：看不到指向 global 的 my-gpt，调用也被 403 拒绝。
	keys, err := apikeys.Open("")
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.Keys = keys
	cnOnly := createKey(t, keys, apikeys.Input{Name: "仅国内", Enabled: true, AllowedTargets: []string{"workbuddy:cn"}})
	scoped := listModels(cnOnly.Secret)
	if _, ok := scoped["my-gpt"]; ok {
		t.Fatalf("仅允许国内版的密钥不应在 /v1/models 看到指向国际版的 my-gpt: %v", scoped["my-gpt"])
	}
	rec := post(h, "/v1/chat/completions", `{"model":"my-gpt","messages":[{"role":"user","content":"hi"}],"stream":true}`, "Authorization", "Bearer "+cnOnly.Secret)
	if rec.Code != 403 {
		t.Fatalf("越过 allowed_targets 应回 403，got %d %s", rec.Code, rec.Body)
	}
}

// TestChannelAndGroupBlockedModelsInGateway 渠道级禁用（models.blocked）与分组级屏蔽在网关选号、跨域合池及 /v1/models 中的协同行为。
func TestChannelAndGroupBlockedModelsInGateway(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cn := &auth.Auth{UID: "cn1", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	gl := &auth.Auth{UID: "g1", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	cu := &crossRealmUpstream{}
	up := cu.client(t, []string{"m-both", "m-cn"}, []string{"m-both", "m-global"})
	if _, err := up.FetchModels(cn); err != nil {
		t.Fatal(err)
	}
	if _, err := up.FetchModels(gl); err != nil {
		t.Fatal(err)
	}

	p := testPoolWith(cn, gl)
	grp, err := p.CreateGroupWithBlocked("受限组", "", []string{"m-cn"})
	if err != nil {
		t.Fatal(err)
	}
	p.SetAccountGroups("cn1", []string{grp.ID})

	live := livecfg.New(livecfg.Snapshot{
		CrossRealm:     livecfg.CrossRealmMerge,
		ChannelBlocked: livecfg.NormalizeChannelBlocked([]string{"global:m-both"}),
	})
	p.SetChannelBlocked(func(target, model string) bool {
		return live.Load().IsChannelBlocked(target, model)
	})
	keys, err := apikeys.Open("")
	if err != nil {
		t.Fatal(err)
	}
	grpKey := createKey(t, keys, apikeys.Input{Name: "受限密钥", Enabled: true, Groups: []string{grp.ID}})
	masterKey := "sk-master"
	liveSnap := live.Load()
	liveSnap.APIKey = masterKey
	live.Store(liveSnap)

	h := NewHandler(Config{
		Pool: p, Upstream: up, GlobalEnabled: true, Keys: keys, Live: live,
	})

	// 1. global:m-both 被渠道禁用：跨域合池下裸名 m-both 只走国内版；显式 global:m-both 回 400 model_unavailable。
	rec := post(h, "/v1/chat/completions", `{"model":"m-both","messages":[{"role":"user","content":"hi"}],"stream":true}`, "Authorization", "Bearer "+masterKey)
	if rec.Code != 200 || cu.lastChat() != "cn.fake" {
		t.Fatalf("渠道禁用国际版后裸名应走国内版: code=%d host=%s body=%s", rec.Code, cu.lastChat(), rec.Body)
	}
	rec = post(h, "/v1/chat/completions", `{"model":"global:m-both","messages":[{"role":"user","content":"hi"}],"stream":true}`, "Authorization", "Bearer "+masterKey)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "model_unavailable") {
		t.Fatalf("点名渠道禁用模型应回 400 model_unavailable: code=%d body=%s", rec.Code, rec.Body)
	}

	// 2. 先预热包级目录缓存，再让 cn1 进入 6004 临时软冷却：
	// 受限分组密钥查 /v1/models 时，cn1 所在分组屏蔽了 m-cn，因此 m-cn 与 cn:m-cn 从目录中过滤；
	// 即使 cn1 因 6004 临时软冷却，m-both 仍保留在 /v1/models 中。
	warmReq := httptest.NewRequest("GET", "/v1/models", nil)
	warmReq.Header.Set("Authorization", "Bearer "+masterKey)
	h.ServeHTTP(httptest.NewRecorder(), warmReq)

	p.Cooldown("cn1", pool.CoolSoft, 5*time.Minute, "6004 busy")
	req := httptest.NewRequest("GET", "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+grpKey.Secret)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, req)
	if listRec.Code != 200 {
		t.Fatalf("GET /v1/models code=%d body=%s", listRec.Code, listRec.Body)
	}
	var out struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	gotIDs := map[string]bool{}
	for _, m := range out.Data {
		gotIDs[m["id"].(string)] = true
	}
	if gotIDs["m-cn"] || gotIDs["cn:m-cn"] {
		t.Fatalf("分组全员拒接的 m-cn 应从 /v1/models 过滤: %v", gotIDs)
	}
	if gotIDs["global:m-both"] {
		t.Fatalf("渠道禁用的 global:m-both 应从 /v1/models 过滤: %v", gotIDs)
	}
	if !gotIDs["m-both"] || !gotIDs["cn:m-both"] {
		t.Fatalf("6004 临时软冷却不应隐藏 m-both: %v", gotIDs)
	}
}
