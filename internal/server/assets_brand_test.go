package server

import (
	"strings"
	"testing"
)

const (
	testBrandName   = "水源喵"
	testBrandSlogan = "一声喵，百川应。"
	testBuyerSlogan = "按使用量和模型范围，选择适合你的套餐。"
)

// dashboardSection returns the markup of one dashboard view, from its
// data-section attribute up to the next view.
func dashboardSection(t *testing.T, html, section string) string {
	t.Helper()
	marker := `data-section="` + section + `"`
	start := strings.Index(html, marker)
	if start < 0 {
		t.Fatalf("dashboard HTML has no %s section", section)
	}
	rest := html[start+len(marker):]
	if end := strings.Index(rest, `data-section="`); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

func TestBrandNameAndMainSloganAreConsistent(t *testing.T) {
	t.Parallel()

	html := string(indexHTML)
	for _, required := range []string{
		`<title>水源喵 · 多模型 AI 网关</title>`,
		`<meta name="description" content="水源喵是喵狐旗下的多模型 AI 网关。`,
		`aria-label="水源喵首页"`,
		`<strong>水源喵</strong><small>WaterMiao</small>`,
		`<p class="eyebrow">多模型 AI 网关</p>`,
		`<h2>一声喵，<span>百川应。</span></h2>`,
		`<h1>欢迎回到水源喵。</h1>`,
		`未绑定吾水阁？`,
		`使用密码或 Passkey 登录`,
		`<h1 id="join-title" tabindex="-1" aria-describedby="join-help">加入水源喵</h1>`,
		`by MeowFox`,
		`aria-label="水源喵控制台"`,
		`<p>` + testBrandSlogan + `</p>`,
	} {
		if !strings.Contains(html, required) {
			t.Fatalf("dashboard HTML is missing brand markup %s", required)
		}
	}
	javascript := string(appJS)
	for _, required := range []string{
		`const brandName = "` + testBrandName + `";`,
		"document.title = `${pageTitle} · ${brandName}`;",
		"byId(\"join-title\").textContent = `加入${brandName}`;",
	} {
		if !strings.Contains(javascript, required) {
			t.Fatalf("dashboard JavaScript is missing brand code %s", required)
		}
	}
	callback := string(oidcCallbackHTML)
	for _, required := range []string{
		`<title>账号授权 · ` + testBrandName + `</title>`,
		`<strong>水源喵</strong><small>WaterMiao</small>`,
		`吾水阁账号授权`,
		`by MeowFox`,
	} {
		if !strings.Contains(callback, required) {
			t.Fatalf("OIDC callback is missing brand markup %s", required)
		}
	}
	// The previous brand and the relay-station wording are gone from every
	// user-facing page.
	for name, content := range map[string]string{
		"notices": string(noticesHTML), "dashboard HTML": html, "dashboard JavaScript": javascript, "OIDC callback": callback,
		"OIDC callback JavaScript": string(oidcCallbackJS),
	} {
		for _, retired := range []string{"百川阁", "BAICHUAN", "众源成流", "聚流成渊", "使用本地账号", "中转站", "AI RELAY"} {
			if strings.Contains(content, retired) {
				t.Fatalf("%s still contains retired brand wording %q", name, retired)
			}
		}
	}
}

func TestBrandIconViews(t *testing.T) {
	t.Parallel()

	svg := string(faviconSVG)
	if !strings.Contains(svg, "水源喵 · 青岚·听泉") || !strings.Contains(svg, "data:image/png;base64,") {
		t.Fatal("legacy favicon path must serve the original WaterMiao mark")
	}
	for _, view := range []string{"mark", "logo", "night"} {
		if !strings.Contains(svg, `<view id="`+view+`"`) {
			t.Errorf("favicon is missing the %q view", view)
		}
	}
}

func TestSellerAndBuyerPagesCarryTheirSubSlogans(t *testing.T) {
	t.Parallel()

	html := string(indexHTML)
	buyer := `<p class="page-slogan user-only" data-page-role="buyer">` + testBuyerSlogan + `</p>`
	for section, want := range map[string]string{
		"providers": `<p class="page-slogan" data-page-role="seller">接入上游账号，管理可用范围。</p>`,
		"my-plans":  `<p class="page-slogan" data-page-role="seller">发布套餐，查看销售收入。</p>`,
		// Owners share this view for the platform egress; only members see the seller slogan.
		"egress-servers": `<p class="page-slogan member-market hidden" data-page-role="seller">配置账号出口，测试节点连通性。</p>`,
		"plans":          buyer,
	} {
		markup := dashboardSection(t, html, section)
		if !strings.Contains(markup, want) {
			t.Fatalf("%s section is missing sub-slogan %s", section, want)
		}
		if strings.Count(markup, `class="page-slogan`) != 1 {
			t.Fatalf("%s section must carry exactly one sub-slogan", section)
		}
	}
	if got := strings.Count(html, `data-page-role="seller"`); got != 3 {
		t.Fatalf("seller descriptions appear %d times, want only the three seller pages", got)
	}
	if got := strings.Count(html, testBuyerSlogan); got != 1 {
		t.Fatalf("buyer sub-slogan appears %d times, want only the plans page", got)
	}
	if !strings.Contains(string(styleCSS), `.view > .section-head .page-slogan {`) {
		t.Fatal("sub-slogans need their own visible style; section-head eyebrows are hidden")
	}
}
