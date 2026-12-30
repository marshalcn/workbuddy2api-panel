package panel

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
)

// TestEntryKeyCannotAccessPanel 管理面只接受管理密钥：入口密钥即使有效也不能
// 通过面板鉴权层；管理密钥仍可进入 mux。
func TestEntryKeyCannotAccessPanel(t *testing.T) {
	const admin = "sk-admin-123456"
	const entryKey = "sk-entry-111111"
	live := livecfg.New(livecfg.Snapshot{
		APIKey:  admin,
		APIKeys: []entry.APIKey{{ID: "k1", Key: entryKey, Realm: entry.RealmGlobal, Enabled: true}},
	})
	p := New(Config{Version: "test", APIKey: admin, Live: live})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/panel/api/nonexistent", nil)
	req.Header.Set("Authorization", "Bearer "+entryKey)
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("入口密钥访问面板应 401，got %d body=%s", rec.Code, rec.Body)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/panel/api/nonexistent", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	p.ServeHTTP(rec, req)
	if rec.Code == http.StatusUnauthorized {
		t.Fatalf("管理密钥应通过面板鉴权层，got 401 body=%s", rec.Body)
	}
}
