package quota

import (
	"fmt"
	"math"
)

// Bonus 是单独加给一个账号（或一把独立 Key）的请求次数与 Token 总额度：购买的加油包、
// 管理员手动加的额度都记在这里。
//
// 它和上限分开存：绑定、更换、编辑权限模板都会用模板的值盖掉账号行上的上限，加过的额度
// 写在上限里就跟着没了。生效的总上限始终是「上限 + Bonus」。花费不需要这一份——账号自己的
// spending_limit 本来就与模板给的相加，也不会被模板覆盖。
type Bonus struct {
	Requests float64 `json:"requests,omitempty"`
	Tokens   float64 `json:"tokens,omitempty"`
}

// IsZero 报告有没有加过。
func (b Bonus) IsZero() bool { return b.Requests == 0 && b.Tokens == 0 }

// AddTo 把加过的额度算进矩阵的累计一列。
func (b Bonus) AddTo(m Matrix) Matrix {
	m.Requests.Lifetime += b.Requests
	m.Tokens.Lifetime += b.Tokens
	return m
}

// BonusPatch 直接改写加过的额度（不是再加一份）；nil 表示不改。
type BonusPatch struct {
	Requests *float64 `json:"requests,omitempty"`
	Tokens   *float64 `json:"tokens,omitempty"`
}

// IsEmpty 报告补丁是否什么都不改。
func (p *BonusPatch) IsEmpty() bool {
	return p == nil || (p.Requests == nil && p.Tokens == nil)
}

// Apply 返回改写之后的值。
func (p *BonusPatch) Apply(current Bonus) (Bonus, error) {
	if p == nil {
		return current, nil
	}
	for _, cell := range []struct {
		metric Metric
		next   *float64
		target *float64
	}{{MetricRequests, p.Requests, &current.Requests}, {MetricTokens, p.Tokens, &current.Tokens}} {
		if cell.next == nil {
			continue
		}
		value, err := NormalizeQuotaValue(cell.metric, *cell.next)
		if err != nil {
			return current, fmt.Errorf("bonus-quota.%s: %w", cell.metric, err)
		}
		*cell.target = value
	}
	return current, nil
}

// RaisedLimit 是在 limit 之上再给 delta 之后的累计上限。累计上限把以前用掉的也算在内，
// 所以原来不限额（0）的要从已经用掉的量起算：不限额时用了 $120 的人再买 $50，上限如果
// 只有 $50，付完钱反而立刻停用。
func RaisedLimit(limit, used, delta float64) float64 {
	if delta <= 0 {
		return limit
	}
	if limit <= 0 {
		limit = math.Max(used, 0)
	}
	return limit + delta
}
