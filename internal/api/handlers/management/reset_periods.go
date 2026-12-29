package management

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/aiaccountstatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/poolperiods"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// PostPublicResetPeriods tells a portal user, or the holder of an API key, how
// the account pools behind their requests renew (package poolperiods). It says
// {"enabled": false} to anyone whose permission profile does not include
// portalaccess.ResetPeriods, which is everyone until the tenant decides
// otherwise. The operator's view of the same is the usage board.
func (h *Handler) PostPublicResetPeriods(c *gin.Context) {
	req, status, message := readPublicLookupRequest(c)
	if message != "" {
		writePublicLookupError(c, status, message)
		return
	}
	subject, ok := h.resolvePublicUsageSubject(c, req.APIKey)
	if !ok {
		return
	}
	if !subject.known() {
		writeError(c, http.StatusUnauthorized, "invalid_api_key", "Invalid API key：该密钥不存在或已停用")
		return
	}
	settings, scope, err := h.publicSubjectAccess(c, subject)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	if !settings.Allowed(scope, portalaccess.ResetPeriods) {
		c.JSON(http.StatusOK, poolperiods.Answer{})
		return
	}
	answer, err := h.resetPeriods(c.Request.Context(), subject, resetPeriodDays(req.Days))
	if err != nil {
		log.WithError(err).Warn("reset periods: could not be computed")
		writeError(c, http.StatusInternalServerError, "reset_periods_failed", "重置周期暂时无法计算，请稍后重试")
		return
	}
	if !settings.Allowed(scope, portalaccess.RequestCosts) {
		answer.WithholdCosts()
	}
	c.JSON(http.StatusOK, answer)
}

// resetPeriodDays leaves two lengths to choose from: each one is a board of its
// own in the cache, and anyone with a key may ask.
func resetPeriodDays(asked int) int {
	if asked > 14 {
		return 30
	}
	return 14
}

func (h *Handler) resetPeriods(ctx context.Context, subject publicUsageSubject, days int) (poolperiods.Answer, error) {
	board, err := h.usageBoard(ctx, subject.TenantID, aiaccountstatus.UsageBoardOptions{Days: days, Overview: true})
	if err != nil {
		return poolperiods.Answer{}, err
	}
	var mine []usage.ConsumerDay
	if len(board.Accounts) > 0 {
		keyID := ""
		if subject.APIKeyRow != nil {
			keyID = subject.APIKeyRow.ID
		}
		if mine, err = usage.QuerySubjectDays(subject.TenantID, subject.EndUserID, keyID, board.Days[0]); err != nil {
			return poolperiods.Answer{}, err
		}
	}
	return poolperiods.Build(board, mine, usage.NowInUsageZone()), nil
}
