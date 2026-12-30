// entry_tasks.go 视频/3D 异步任务的入口归属与可见性。
//
// 任务在提交时记录提交域与入口密钥身份（id/name 快照，绝不存密钥原文）。
// 管理密钥（或零密钥未鉴权部署）可访问全部任务；入口密钥只能访问同密钥、同域提交的
// 任务，跨密钥/跨域/未归属旧任务一律按“任务不存在”处理，不泄露任务存在性。
package server

import (
	"net/http"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
)

// entryTaskKeyIdentity 返回提交请求的入口密钥身份（管理/未鉴权为空）。
func entryTaskKeyIdentity(r *http.Request) (keyID, keyName string) {
	info := entryAuthFrom(r)
	return info.KeyID, info.KeyName
}

// entryKeyScoped 报告请求是否由入口密钥发起（需要按密钥隔离任务可见性）。
// 管理密钥与零密钥部署 KeyID 为空 → 不加密钥级限制。
func entryKeyScoped(r *http.Request) bool {
	return entryAuthFrom(r).KeyID != ""
}

// entryTaskAccessAllowed 统一任务可见性校验（视频查询/内容获取、3D 查询共用）。
//
//   - 域必须与提交域一致（保留既有跨域隔离，管理密钥也不能借默认域越权看到另一域）；
//   - 管理密钥/未鉴权部署（KeyID 为空）可访问该域全部任务，包括旧的无归属记录；
//   - 入口密钥只能访问同 KeyID 的任务；旧任务/收养任务缺身份（ownerKeyID 空）不暴露。
func entryTaskAccessAllowed(r *http.Request, ownerRealm, ownerKeyID string) bool {
	if ownerRealm == "" {
		ownerRealm = entry.RealmCN
	}
	if entryRealm(r) != ownerRealm {
		return false
	}
	info := entryAuthFrom(r)
	if info.KeyID == "" {
		return true
	}
	if ownerKeyID == "" {
		return false
	}
	return info.KeyID == ownerKeyID
}
