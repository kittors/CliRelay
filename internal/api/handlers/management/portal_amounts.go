package management

import (
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// 门户与公开查询页上的金额都是乘过计费倍率的，管理员定的倍率和原价只给管理端看。门户用户给
// 自己的 Key 另定的倍率（enduser/owner_rate.go）是他自己的，照样给他看。

// portalUserView 是交给门户的账号：倍率去掉，总额度合成一个数（管理端分成「模板给的」
// 与「账号自己的」两份），再按 display 去掉管理员没给看的数字。
func portalUserView(user enduser.User, display portalDisplay) enduser.User {
	user.SpendingLimit += user.ProfileSpendingLimit
	user.QuotaLimits.Cost.Lifetime = user.SpendingLimit
	user.ProfileSpendingLimit = 0
	user.Bonus = quota.Bonus{}
	user.Pricing, user.ProfilePricing = quota.Pricing{}, quota.Pricing{}
	user.RealSpending = nil
	return display.user(user)
}

func portalKeyView(key enduser.APIKey, display portalDisplay) enduser.APIKey {
	key.Pricing, key.OwnerPricing = key.OwnerPricing, quota.Pricing{}
	key.RealSpending = nil
	return display.key(key)
}

// bindPortalKeyMutation 是门户用户改自己的 Key。这里的倍率是他给自己这把 Key 定的，碰不到
// 管理员设的那个；它和子额度、按模型规则一起，要管理员开放了才能改，模板另有一个开关。
func (h *Handler) bindPortalKeyMutation(c *gin.Context, user enduser.User) (keyMutationBody, enduser.KeyPatch, bool) {
	body, patch, ok := bindKeyMutation(c)
	if !ok {
		return body, patch, false
	}
	patch.OwnerPricing, patch.Pricing = patch.Pricing, nil
	if patch.ChangesLimits() && !h.portalFeatureGiven(c, user, portalaccess.KeyLimits) {
		return body, enduser.KeyPatch{}, false
	}
	if patch.TemplateID != nil && !h.portalFeatureGiven(c, user, portalaccess.KeyTemplates) {
		return body, enduser.KeyPatch{}, false
	}
	return body, patch, true
}
