// media_tasks.go 视频/3D 异步任务列表（面板任务中心与 /v1/media/tasks 共用）。
//
// 任务列表只输出归属身份（key_id / key_name 快照或当前名称）与任务公开信息，
// 绝不包含密钥原文。管理密钥（或零密钥未鉴权部署）可见全部任务；入口密钥只能
// 看到同密钥、同域提交的任务（跨密钥/跨域/无归属旧任务不出现）。
package server

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
)

const (
	mediaTaskListDefaultLimit = 50
	mediaTaskListMaxLimit     = 200
)

type mediaTaskRow struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"` // video | 3d
	Realm       string  `json:"realm"`
	KeyID       string  `json:"key_id"`
	KeyName     string  `json:"key_name"`
	Model       string  `json:"model"`
	Status      string  `json:"status"`
	Created     string  `json:"created"`
	CreatedAt   int64   `json:"created_at"`
	Credit      float64 `json:"credit"`
	CreditKnown bool    `json:"credit_known"`
	URL         string  `json:"url,omitempty"`
	Error       string  `json:"error,omitempty"`
}

type videoTaskListed struct {
	ID string
	videoTaskOwner
}

type threeDTaskListed struct {
	ID string
	threeDTaskOwner
}

func (s *videoTaskStore) listOwners() []videoTaskListed {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]videoTaskListed, 0, len(s.m))
	for id, o := range s.m {
		out = append(out, videoTaskListed{ID: id, videoTaskOwner: *o})
	}
	return out
}

func (s *threeDTaskStore) listOwners() []threeDTaskListed {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]threeDTaskListed, 0, len(s.m))
	for id, o := range s.m {
		out = append(out, threeDTaskListed{ID: id, threeDTaskOwner: *o})
	}
	return out
}

func mediaTaskRealmOrCN(realm string) string {
	if strings.TrimSpace(realm) == "" {
		return entry.RealmCN
	}
	return realm
}

func (h *Handler) mediaTaskKeyName(keyID, snapshot string) string {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" {
		return ""
	}
	if h != nil {
		snap := h.loadLive()
		for _, k := range snap.APIKeys {
			if strings.TrimSpace(k.ID) == keyID {
				if n := strings.TrimSpace(k.Name); n != "" {
					return n
				}
			}
		}
	}
	if n := strings.TrimSpace(snapshot); n != "" {
		return n
	}
	return keyID
}

func (h *Handler) mediaTaskRows() []mediaTaskRow {
	rows := make([]mediaTaskRow, 0)
	for _, item := range h.videoLedger.listOwners() {
		o := item.videoTaskOwner
		st := o.State
		status := st.Status
		if status == "" {
			status = "queued"
		}
		url := ""
		if len(st.URLs) > 0 {
			url = st.URLs[0]
		}
		credit, known := o.Credit, o.HasUsage
		if !known && st.Credit > 0 {
			credit, known = st.Credit, true
		}
		rows = append(rows, mediaTaskRow{
			ID:          item.ID,
			Kind:        "video",
			Realm:       mediaTaskRealmOrCN(o.Realm),
			KeyID:       strings.TrimSpace(o.KeyID),
			KeyName:     h.mediaTaskKeyName(o.KeyID, o.KeyName),
			Model:       o.Model,
			Status:      status,
			Created:     o.Created.Format(time.RFC3339),
			CreatedAt:   o.Created.Unix(),
			Credit:      credit,
			CreditKnown: known,
			URL:         url,
			Error:       st.ErrorText,
		})
	}
	for _, item := range h.threeDLedger.listOwners() {
		o := item.threeDTaskOwner
		st := o.State
		status := st.Status
		if status == "" {
			status = "PROCESSING"
		}
		credit, known := o.Credit, o.HasUsage
		if !known && st.Credit > 0 {
			credit, known = st.Credit, true
		}
		rows = append(rows, mediaTaskRow{
			ID:          item.ID,
			Kind:        "3d",
			Realm:       mediaTaskRealmOrCN(o.Realm),
			KeyID:       strings.TrimSpace(o.KeyID),
			KeyName:     h.mediaTaskKeyName(o.KeyID, o.KeyName),
			Model:       o.Model,
			Status:      status,
			Created:     o.Created.Format(time.RFC3339),
			CreatedAt:   o.Created.Unix(),
			Credit:      credit,
			CreditKnown: known,
			URL:         st.ResultURL,
			Error:       st.ErrorText,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].CreatedAt != rows[j].CreatedAt {
			return rows[i].CreatedAt > rows[j].CreatedAt
		}
		if rows[i].Kind != rows[j].Kind {
			return rows[i].Kind < rows[j].Kind
		}
		return rows[i].ID < rows[j].ID
	})
	return rows
}

func mediaTaskListLimit(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return mediaTaskListDefaultLimit
	}
	if n > mediaTaskListMaxLimit {
		return mediaTaskListMaxLimit
	}
	return n
}

func mediaTasksPayload(rows []mediaTaskRow) map[string]any {
	video, threeD, pending := 0, 0, 0
	for _, row := range rows {
		if row.Kind == "3d" {
			threeD++
			if row.Status != "DONE" && row.Status != "FAIL" {
				pending++
			}
		} else {
			video++
			switch row.Status {
			case "completed", "failed", "succeeded", "success":
			default:
				pending++
			}
		}
	}
	if rows == nil {
		rows = []mediaTaskRow{}
	}
	return map[string]any{
		"tasks": rows,
		"stats": map[string]any{
			"total":   len(rows),
			"video":   video,
			"three_d": threeD,
			"pending": pending,
		},
	}
}

// MediaTasks 返回管理面使用的全部任务快照（按创建时间倒序，limit<=0 用默认值）。
func (h *Handler) MediaTasks(limit int) map[string]any {
	if limit <= 0 {
		limit = mediaTaskListDefaultLimit
	}
	if limit > mediaTaskListMaxLimit {
		limit = mediaTaskListMaxLimit
	}
	rows := h.mediaTaskRows()
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return mediaTasksPayload(rows)
}

// entryTaskListAccessAllowed 列表可见性：管理密钥/未鉴权部署看全部域全部任务；
// 入口密钥只能看同密钥且同域的已归属任务（未归属旧任务不暴露）。
func entryTaskListAccessAllowed(r *http.Request, ownerRealm, ownerKeyID string) bool {
	info := entryAuthFrom(r)
	if info.KeyID == "" {
		return true
	}
	keyID := strings.TrimSpace(ownerKeyID)
	if keyID == "" || keyID != info.KeyID {
		return false
	}
	return entryRealm(r) == mediaTaskRealmOrCN(ownerRealm)
}

// mediaTasks GET /v1/media/tasks?limit=50：按当前调用者可见性返回最近视频/3D 任务。
func (h *Handler) mediaTasks(w http.ResponseWriter, r *http.Request) {
	limit := mediaTaskListLimit(r.URL.Query().Get("limit"))
	rows := h.mediaTaskRows()
	if entryKeyScoped(r) {
		filtered := make([]mediaTaskRow, 0, len(rows))
		for _, row := range rows {
			if entryTaskListAccessAllowed(r, row.Realm, row.KeyID) {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	if len(rows) > limit {
		rows = rows[:limit]
	}
	writeJSON(w, http.StatusOK, mediaTasksPayload(rows))
}
