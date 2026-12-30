package main

import (
	"github.com/misakano7545/workbuddy2api-panel/internal/modelrules"
)

// ModelRuleWarnings 返回加载期模型规则迁移提示（面板配置接口透出）。
func (c *Config) ModelRuleWarnings() []string {
	if c == nil {
		return nil
	}
	return modelrules.Warnings(c.Models.Aliases, c.Models.Routes, c.Models.BareRealm)
}

// DeprecatedConfigFields 返回配置中已废弃但仍兼容解析的字段（面板提示迁移，不再提供编辑）。
func (c *Config) DeprecatedConfigFields() []string {
	return []string{"models.bare_realm"}
}

// ValidateModelRuleScopes 在保存配置时强制要求修正跨域别名/路由。
func ValidateModelRuleScopes(c *Config) error {
	if c == nil {
		return nil
	}
	return modelrules.ValidateScopes(c.Models.Aliases, c.Models.Routes)
}
