// observability.go 面板只读观测接口的入口密钥/域归属筛选与汇总辅助。
// 归档/日志/用量里的归属字段只记录 key_id 与 key_name（绝不记录密钥原文）；
// 展示时优先按 id 查当前名称，名称缺失则回落写入时快照或 id，旧数据归入未归属/历史。
package panel

import (
	"net/url"
	"sort"
	"strings"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/ratelimit"
	"github.com/misakano7545/workbuddy2api-panel/internal/reqlog"
	"github.com/misakano7545/workbuddy2api-panel/internal/usage"
)

// normalizeAttributionRealm 归一 realm 查询参数：intl→global，unattributed/history
// 保留为特殊筛选标记，非法值原样返回（由筛选层自然不匹配）。
func normalizeAttributionRealm(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	switch strings.ToLower(raw) {
	case "unattributed", "history", "legacy", "none", "未归属", "未归属/历史", "历史":
		return strings.ToLower(raw)
	}
	if r, ok := entry.NormalizeRealm(raw); ok {
		return r
	}
	return raw
}

// attributionFilterFromQuery 解析面板只读接口通用的 realm / key_id / key_name / key 参数。
func attributionFilterFromQuery(q url.Values) (realm, keyID, keyName, key string) {
	if q == nil {
		return
	}
	realm = normalizeAttributionRealm(q.Get("realm"))
	keyID = strings.TrimSpace(q.Get("key_id"))
	keyName = strings.TrimSpace(q.Get("key_name"))
	key = strings.TrimSpace(q.Get("key"))
	return
}

// reqLogFilterFromQuery 把查询串转成 reqlog.Filter（request_logs / request_metrics /
// usage_conversations 共用同一筛选口径）。
func reqLogFilterFromQuery(q url.Values) reqlog.Filter {
	realm, keyID, keyName, key := attributionFilterFromQuery(q)
	return reqlog.Filter{
		Outcome:   q.Get("outcome"),
		Account:   q.Get("account"),
		Model:     q.Get("model"),
		ClientIP:  q.Get("client_ip"),
		UserAgent: q.Get("user_agent"),
		Realm:     realm,
		KeyID:     keyID,
		KeyName:   keyName,
		Key:       key,
		From:      parseTimeParam(q.Get("from")),
		To:        parseTimeParam(q.Get("to")),
	}
}

// liveKeyNames 返回当前 live 快照中的 id→名称（含停用密钥，供历史记录显示当前名）。
func (p *Panel) liveKeyNames() map[string]string {
	if p == nil || p.cfg.Live == nil {
		return nil
	}
	keys := p.cfg.Live.Load().APIKeys
	if len(keys) == 0 {
		return nil
	}
	names := make(map[string]string, len(keys))
	for _, k := range keys {
		id := strings.TrimSpace(k.ID)
		if id == "" {
			continue
		}
		names[id] = strings.TrimSpace(k.Name)
	}
	return names
}

// resolveKeyDisplayName 按 id 找当前名称，找不到则保留写入快照，再回落 id；
// 无 key_id 的旧数据归入“未归属/历史”。
func resolveKeyDisplayName(names map[string]string, keyID, snapshot string) string {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" {
		return usage.UnattributedKeyLabel
	}
	if n := strings.TrimSpace(names[keyID]); n != "" {
		return n
	}
	if n := strings.TrimSpace(snapshot); n != "" {
		return n
	}
	return keyID
}

// enrichUsageKeyNames 用当前 live 名称刷新 by_key 行的展示名（按 id 查当前名，
// 删除/移出配置后保留用量快照名；旧数据未归属行保持占位标签）。
func enrichUsageKeyNames(snap *usage.Snapshot, names map[string]string) {
	if snap == nil {
		return
	}
	if snap.ByKey == nil {
		snap.ByKey = []usage.KeyAgg{}
	}
	for i := range snap.ByKey {
		row := &snap.ByKey[i]
		if strings.TrimSpace(row.KeyID) == "" {
			row.KeyName = usage.UnattributedKeyLabel
			row.Unattributed = true
			continue
		}
		row.KeyName = resolveKeyDisplayName(names, row.KeyID, row.KeyName)
	}
}

// enrichEventKeyNames 为归档/最近事件补齐当前密钥名称（按 id 查 live，快照兜底）。
// 空 key_id 的旧记录保持空字段，读取与筛选不受影响；汇总行归入未归属/历史。
func enrichEventKeyNames(events []reqlog.Event, names map[string]string) {
	for i := range events {
		id := strings.TrimSpace(events[i].KeyID)
		if id == "" {
			continue
		}
		events[i].KeyName = resolveKeyDisplayName(names, id, events[i].KeyName)
	}
}

// sumEventsByKey 把一组归档事件按入口密钥身份汇总（用于 request_logs 的 by_key）。
func sumEventsByKey(events []reqlog.Event, names map[string]string) []usage.KeyAgg {
	byID := map[string]*usage.KeyAgg{}
	order := []string{}
	for i := range events {
		e := &events[i]
		keyID := strings.TrimSpace(e.KeyID)
		row := byID[keyID]
		if row == nil {
			row = &usage.KeyAgg{KeyID: keyID}
			if keyID == "" {
				row.KeyName = usage.UnattributedKeyLabel
				row.Unattributed = true
			} else {
				row.KeyName = resolveKeyDisplayName(names, keyID, e.KeyName)
			}
			byID[keyID] = row
			order = append(order, keyID)
		} else if keyID != "" && strings.TrimSpace(row.KeyName) == "" {
			row.KeyName = resolveKeyDisplayName(names, keyID, e.KeyName)
		}
		row.Requests++
		if !e.OK {
			row.Errors++
		}
		row.PromptTokens += e.PromptTokens
		row.CompletionTok += e.CompletionTokens
		total := e.TotalTokens
		if total <= 0 {
			total = e.PromptTokens + e.CompletionTokens
		}
		row.TotalTokens += total
		if e.HasCredit {
			row.Credits += e.Credit
			row.CreditSamples++
			if e.TotalTokens > 0 {
				row.CreditTokens += e.TotalTokens
			} else if total > 0 {
				row.CreditTokens += total
			}
		}
	}
	out := make([]usage.KeyAgg, 0, len(order))
	for _, id := range order {
		row := byID[id]
		if row.KeyID != "" {
			row.KeyName = resolveKeyDisplayName(names, row.KeyID, row.KeyName)
		}
		if row.CreditTokens > 0 {
			row.CreditsPer1MTokens = row.Credits / float64(row.CreditTokens) * 1_000_000
		}
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalTokens != out[j].TotalTokens {
			return out[i].TotalTokens > out[j].TotalTokens
		}
		if out[i].Requests != out[j].Requests {
			return out[i].Requests > out[j].Requests
		}
		if out[i].KeyID != out[j].KeyID {
			return out[i].KeyID < out[j].KeyID
		}
		return out[i].KeyName < out[j].KeyName
	})
	return out
}

// filterLimitEvents 按 realm/key 查询参数筛选限流事件（只读观测；不传参数保持全部），
// 同时按 live 当前名称刷新 key_name（删除后保留写入快照）。
func (p *Panel) filterLimitEvents(events []ratelimit.LimitEvent, q url.Values) []ratelimit.LimitEvent {
	names := p.liveKeyNames()
	enriched := make([]ratelimit.LimitEvent, len(events))
	copy(enriched, events)
	for i := range enriched {
		if strings.TrimSpace(enriched[i].KeyID) != "" {
			enriched[i].KeyName = resolveKeyDisplayName(names, enriched[i].KeyID, enriched[i].KeyName)
		}
	}
	realm, keyID, keyName, key := attributionFilterFromQuery(q)
	if realm == "" && keyID == "" && keyName == "" && key == "" {
		return enriched
	}
	out := make([]ratelimit.LimitEvent, 0, len(enriched))
	for _, ev := range enriched {
		if realm != "" && normalizeAttributionRealm(ev.Realm) != realm {
			continue
		}
		if keyID != "" {
			if isUnattributedQuery(keyID) {
				if strings.TrimSpace(ev.KeyID) != "" {
					continue
				}
			} else if !containsFoldPanel(ev.KeyID, keyID) {
				continue
			}
		}
		if keyName != "" {
			if isUnattributedQuery(keyName) {
				if strings.TrimSpace(ev.KeyID) != "" {
					continue
				}
			} else if !containsFoldPanel(ev.KeyName, keyName) && !containsFoldPanel(ev.KeyID, keyName) {
				continue
			}
		}
		if key != "" {
			if isUnattributedQuery(key) {
				if strings.TrimSpace(ev.KeyID) != "" {
					continue
				}
			} else if !containsFoldPanel(ev.KeyID, key) && !containsFoldPanel(ev.KeyName, key) {
				continue
			}
		}
		out = append(out, ev)
	}
	return out
}

func isUnattributedQuery(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "unattributed", "history", "legacy", "none", "未归属", "未归属/历史", "历史":
		return true
	}
	return false
}

func containsFoldPanel(haystack, needle string) bool {
	needle = strings.TrimSpace(needle)
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}
