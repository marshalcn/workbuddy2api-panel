package modelrules

import (
	"strings"
	"testing"
)

func TestListScopeReplaceAndToggle(t *testing.T) {
	existing := []string{"shared", "cn:old-cn", "global:keep", "cn:dup"}
	got := ScopeList(existing, "cn")
	if strings.Join(got, ",") != "shared,old-cn,dup" {
		t.Fatalf("cn scope=%v", got)
	}
	next, err := ReplaceList(existing, "cn", []string{"new", "cn:other"})
	if err != nil {
		t.Fatal(err)
	}
	want := "global:shared,global:keep,cn:new,cn:other"
	if strings.Join(next, ",") != want {
		t.Fatalf("replace=%v want %s", next, want)
	}
	if _, err := ReplaceList(existing, "cn", []string{"global:x"}); err == nil || !strings.Contains(err.Error(), "global") {
		t.Fatalf("跨域列表提交应报错: %v", err)
	}
	// 行内增删：加当前域模型写精确条目，保留另一域；删共享同名模型时物化另一域。
	added := SetListMember(existing, "cn", "new", true)
	if strings.Join(added, ",") != "shared,cn:old-cn,global:keep,cn:dup,cn:new" {
		t.Fatalf("toggle add=%v", added)
	}
	removed := SetListMember(existing, "cn", "shared", false)
	if strings.Join(removed, ",") != "global:shared,cn:old-cn,global:keep,cn:dup" {
		t.Fatalf("toggle remove=%v", removed)
	}
}

func TestAliasScopeReplaceAndCross(t *testing.T) {
	existing := []string{
		"shared=old-target",
		"cn:old=target-cn",
		"global:keep=target-global",
		"cn:legacy=global:leak",
	}
	got := ScopeAliases(existing, "cn")
	if strings.Join(got, ",") != "shared=old-target,old=target-cn" {
		t.Fatalf("cn alias scope=%v", got)
	}
	if _, bad := AliasCrossMessage("cn:legacy=global:leak"); !bad {
		t.Fatal("跨域别名应告警")
	}
	if msg, bad := AliasCrossMessage("cn:ok=cn:fine"); bad {
		t.Fatalf("同域别名不应告警: %s", msg)
	}
	next, err := ReplaceAliases(existing, "cn", []string{"new=new-target", "prefixed=cn:same-realm"})
	if err != nil {
		t.Fatal(err)
	}
	want := "global:shared=old-target,global:keep=target-global,cn:new=new-target,cn:prefixed=same-realm"
	if strings.Join(next, ",") != want {
		t.Fatalf("replace aliases=%v want %s", next, want)
	}
	if _, err := ReplaceAliases(nil, "cn", []string{"x=global:y"}); err == nil || !strings.Contains(err.Error(), "global:y") {
		t.Fatalf("跨域目标应报错并指出目标: %v", err)
	}
	if _, err := ReplaceAliases(nil, "cn", []string{"global:x=y"}); err == nil || !strings.Contains(err.Error(), "global:x") {
		t.Fatalf("跨域源应报错并指出源: %v", err)
	}
}

func TestRouteScopeReplaceAndCross(t *testing.T) {
	existing := []Route{
		{Realm: "cn", Match: "old", Target: "old-target"},
		{Realm: "global", Match: "keep", Target: "keep-target"},
		{Match: "shared", Target: "shared-target"},
		{Match: "legacy", Target: "global:leak"},
	}
	got := ScopeRoutes(existing, "cn")
	if len(got) != 2 || got[0].Match != "old" || got[0].Realm != "" || got[1].Match != "shared" || got[1].Target != "shared-target" {
		t.Fatalf("cn routes=%+v", got)
	}
	if _, bad := RouteCrossMessage(0, Route{Match: "m", Target: "global:x"}); !bad {
		t.Fatal("跨域路由应告警")
	}
	next, err := ReplaceRoutes(existing, "cn", []Route{
		{Match: "new", Target: "new-target", OverrideCatalog: true},
		{Match: "same", Target: "cn:same-target"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(next) != 5 {
		t.Fatalf("routes=%+v want 5", next)
	}
	seen := map[string]Route{}
	for _, rt := range next {
		seen[rt.Realm+"|"+rt.Match] = rt
	}
	if seen["global|keep"].Target != "keep-target" || seen["global|shared"].Target != "shared-target" || seen["global|legacy"].Target != "leak" {
		t.Fatalf("另一域/共享路由保留不对: %+v", next)
	}
	if seen["cn|new"].Target != "new-target" || !seen["cn|new"].OverrideCatalog || seen["cn|same"].Target != "same-target" {
		t.Fatalf("新路由不对: %+v", next)
	}
	if _, ok := seen["cn|old"]; ok {
		t.Fatalf("旧 cn 路由应删除: %+v", next)
	}
	if _, err := ReplaceRoutes(nil, "cn", []Route{{Match: "m", Target: "global:t"}}); err == nil || !strings.Contains(err.Error(), "global:t") {
		t.Fatalf("跨域路由保存应报错: %v", err)
	}
}

func TestStringMapScopeReplaceAndCross(t *testing.T) {
	existing := map[string]string{
		"shared":        "high",
		"cn:old":        "low",
		"global:keep":   "xhigh",
		"cn:override":   "high",
		"shared-change": "high",
	}
	got := ScopeStringMap(existing, "cn")
	if got["shared"] != "high" || got["old"] != "low" || got["keep"] != "" || got["override"] != "high" {
		t.Fatalf("cn map=%v", got)
	}
	next, err := ReplaceStringMap(existing, "cn", map[string]string{"new": "max", "cn:n": "off"})
	if err != nil {
		t.Fatal(err)
	}
	if next["global:shared"] != "high" || next["global:keep"] != "xhigh" || next["global:shared-change"] != "high" {
		t.Fatalf("另一域物化保留不对: %v", next)
	}
	if next["cn:new"] != "max" || next["cn:n"] != "off" {
		t.Fatalf("当前域新值不对: %v", next)
	}
	if _, exists := next["cn:old"]; exists {
		t.Fatalf("旧当前域键应删除: %v", next)
	}
	if _, exists := next["shared"]; exists {
		t.Fatalf("共享裸键应物化不留裸键: %v", next)
	}
	if _, err := ReplaceStringMap(nil, "cn", map[string]string{"global:x": "high"}); err == nil || !strings.Contains(err.Error(), "global") {
		t.Fatalf("跨域键应报错: %v", err)
	}
}

func TestValidateScopesAndWarnings(t *testing.T) {
	aliases := []string{"cn:a=global:b"}
	routes := []Route{{Match: "m", Target: "global:t"}}
	if err := ValidateScopes(aliases, routes); err == nil ||
		!strings.Contains(err.Error(), "cn:a") || !strings.Contains(err.Error(), "global:b") ||
		!strings.Contains(err.Error(), "global:t") {
		t.Fatalf("校验错误应指出源/目标: %v", err)
	}
	warns := Warnings(aliases, routes, "auto")
	joined := strings.Join(warns, "\n")
	for _, want := range []string{"bare_realm", "models.aliases", "cn:a", "global:b", "models.routes", "global:t"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warnings 缺 %q: %v", want, warns)
		}
	}
	if err := ValidateScopes([]string{"cn:a=b", "shared=x", "global:g=global:gg"}, []Route{
		{Realm: "cn", Match: "m", Target: "t"},
		{Match: "s", Target: "x"},
	}); err != nil {
		t.Fatalf("合法同域/共享规则被拒: %v", err)
	}
}
