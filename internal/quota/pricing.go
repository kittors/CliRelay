package quota

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// 计费倍率：一次请求按模型价格算出原价（输入、输出、缓存都在内）后，乘上倍率才是
// 从额度里扣掉的金额。原价 $1、倍率 0.6，就只扣 $0.6。
//
// 倍率设在三处，越具体的越优先：Key，其次账号，最后权限模板；都没有就是默认的 1。
// 模板的倍率不像模板的额度那样锁住账号：绑定模板的账号可以有自己的倍率。
//
// 只有 Key 用户和门户用户看到的金额、以及他们的额度按倍率算；后台统计与 AI 账号的
// 花费始终是原价。
//
// 门户用户还可以给自己的 Key 另定一个倍率（NormalizeOwnerPricing），同样从原价算起。它只管
// 这把 Key 自己的额度和拿着这把 Key 的人看到的金额；账号被扣多少仍由上面三处决定。
//
// 每一处可以给所有模型一个倍率，再给个别模型、一家的模型或有某种能力的模型
// （model_groups.go）另设；每个倍率都能按钟点变（rate_schedule.go）。
//
// 倍率只在写请求记录时按请求的时刻取一次，随记录存下（request_logs.billing_rate），
// 所以改倍率只影响之后的请求，历史花费不会跟着变。

const (
	// DefaultBillingRate 是没有配置倍率时的取值：按原价扣。
	DefaultBillingRate = 1.0
	// MaxBillingRate 拦住明显的笔误（把 0.6 写成 60000）。
	MaxBillingRate = 1000.0
	// MaxModelRates 与按模型规则同量级，见 MaxModelRules。
	MaxModelRates = 50
	// billingRateScale 把倍率规范到 4 位小数，面板显示的就是实际用来计算的值。
	billingRateScale = 10000
)

// ModelRate 给命中 Models 任一项的模型单独设倍率，替代默认倍率。一项是模型名（可以
// 带 *），也可以是一类模型（series:claude、tag:image）。
type ModelRate struct {
	ID     string   `json:"id"`
	Models []string `json:"models"`
	Rate   float64  `json:"rate"`
	// Schedule 是另有倍率的时段，其余时间用 Rate。
	Schedule []RateWindow `json:"schedule,omitempty"`
}

func (r ModelRate) covers(model BilledModel) bool {
	return slices.ContainsFunc(r.Models, model.is)
}

// Pricing 是一把 Key、一个账号或一个权限模板的计费倍率，存在各表的 pricing 列。
type Pricing struct {
	// Rate 是所有模型的倍率；nil 表示这一层没有设，看下一层。0 是合法取值：这些请求
	// 不扣额度。显式的 1 也要保留：它表示「这个人按原价」，会盖住模板上的折扣。
	Rate *float64 `json:"rate,omitempty"`
	// Schedule 是所有模型另有倍率的时段。只有设了 Rate 才能有：平时没有自己的数，
	// 就说不清这一层到底设没设。
	Schedule []RateWindow `json:"schedule,omitempty"`
	// ModelRates 按配置顺序匹配，取第一条命中的。同一层里写着模型名的排在写着一类
	// 模型的前面（NormalizePricing），「Claude 全部 0.8、其中 Opus 1.2」怎么写都对。
	ModelRates []ModelRate `json:"model-rates,omitempty"`
}

// IsZero 报告是否没有配置任何倍率。
func (p Pricing) IsZero() bool {
	return p.Rate == nil && len(p.ModelRates) == 0
}

// Clone 深拷贝倍率。
func (p Pricing) Clone() Pricing {
	out := Pricing{}
	if p.Rate != nil {
		rate := *p.Rate
		out.Rate = &rate
	}
	out.Schedule = slices.Clone(p.Schedule)
	if len(p.ModelRates) > 0 {
		out.ModelRates = make([]ModelRate, len(p.ModelRates))
		for i, item := range p.ModelRates {
			item.Models = append([]string(nil), item.Models...)
			item.Schedule = slices.Clone(item.Schedule)
			out.ModelRates[i] = item
		}
	}
	return out
}

// Over 把这一层叠在 base 之上，得到两层合起来的倍率：这一层设了的（按模型的，或对
// 所有模型的）优先，没设到的模型看 base。
func (p Pricing) Over(base Pricing) Pricing {
	out := p.Clone()
	if out.Rate != nil {
		// 这一层已经给所有模型定了倍率，下一层不会再被用到。
		return out
	}
	base = base.Clone()
	out.Rate, out.Schedule = base.Rate, base.Schedule
	taken := make(map[string]struct{})
	for _, item := range out.ModelRates {
		for _, model := range item.Models {
			taken[NormalizeModelPattern(model)] = struct{}{}
		}
	}
	for _, item := range base.ModelRates {
		models := make([]string, 0, len(item.Models))
		for _, model := range item.Models {
			if _, dup := taken[NormalizeModelPattern(model)]; !dup {
				models = append(models, model)
			}
		}
		if len(models) > 0 {
			item.Models = models
			out.ModelRates = append(out.ModelRates, item)
		}
	}
	return out
}

// ratesOf 返回管着这个模型的那一条：平时的倍率和另有倍率的时段。
func (p Pricing) ratesOf(model BilledModel) (float64, []RateWindow) {
	for _, item := range p.ModelRates {
		if item.covers(model) {
			return item.Rate, item.Schedule
		}
	}
	if p.Rate != nil {
		return *p.Rate, p.Schedule
	}
	return DefaultBillingRate, nil
}

// RateAt 返回模型 model 在 at 那一刻的倍率。和按模型规则一样按请求记录里的模型名
// 匹配，也就是改写与降级之后实际使用的模型。at 要在服务器的时区里。
func (p Pricing) RateAt(model BilledModel, at time.Time) float64 {
	rate, schedule := p.ratesOf(model)
	return scheduledRate(rate, schedule, at)
}

// NextChange 返回这个模型的倍率下次变成多少、什么时候变；不会变是 nil。
func (p Pricing) NextChange(model BilledModel, at time.Time) *RateChange {
	rate, schedule := p.ratesOf(model)
	return nextRateChange(rate, schedule, at)
}

// RealSpending 是一个账号或一把 Key 按原价算的花费，只给管理端：额度进度上的「已用」
// 是乘过倍率的，两者不同才需要单独给出。重置额度不影响它。
type RealSpending struct {
	Day      float64 `json:"day"`
	Lifetime float64 `json:"lifetime"`
}

// NormalizeBillingRate 校验并规范一个倍率。
func NormalizeBillingRate(rate float64) (float64, error) {
	switch {
	case math.IsNaN(rate) || math.IsInf(rate, 0):
		return 0, fmt.Errorf("rate must be a number")
	case rate < 0:
		return 0, fmt.Errorf("rate must not be negative")
	case rate > MaxBillingRate:
		return 0, fmt.Errorf("rate must not exceed %g", MaxBillingRate)
	}
	return math.Round(rate*billingRateScale) / billingRateScale, nil
}

// NormalizePricing 校验并规范化倍率配置。
func NormalizePricing(pricing Pricing) (Pricing, error) {
	out := Pricing{}
	if pricing.Rate != nil {
		rate, err := NormalizeBillingRate(*pricing.Rate)
		if err != nil {
			return Pricing{}, policyError("pricing.rate", "%s", err.Error())
		}
		out.Rate = &rate
	} else if len(pricing.Schedule) > 0 {
		return Pricing{}, policyError("pricing.rate", "is required with time windows: it applies the rest of the time")
	}
	var err error
	if out.Schedule, err = normalizeSchedule("pricing.schedule", pricing.Schedule); err != nil {
		return Pricing{}, err
	}
	if len(pricing.ModelRates) > MaxModelRates {
		return Pricing{}, policyError("pricing.model-rates", "at most %d entries", MaxModelRates)
	}
	ids := make(map[string]struct{}, len(pricing.ModelRates))
	owner := make(map[string]int, len(pricing.ModelRates))
	for i, item := range pricing.ModelRates {
		field := fmt.Sprintf("pricing.model-rates[%d]", i)
		id, err := normalizeEntryID(field+".id", item.ID, ids)
		if err != nil {
			return Pricing{}, err
		}
		models, err := normalizePatterns(field+".models", item.Models)
		if err != nil {
			return Pricing{}, err
		}
		for j, model := range models {
			if isModelGroup(model) && !validateModelGroup(model) {
				return Pricing{}, policyError(fmt.Sprintf("%s.models[%d]", field, j), "unknown model series or tag %q", model)
			}
			key := NormalizeModelPattern(model)
			if first, dup := owner[key]; dup {
				// 只有第一条会生效，第二条留着只会让人以为改了却没变化。
				return Pricing{}, policyError(fmt.Sprintf("%s.models[%d]", field, j),
					"model %q already has a rate in entry %d", strings.TrimSpace(model), first+1)
			}
			owner[key] = i
		}
		rate, err := NormalizeBillingRate(item.Rate)
		if err != nil {
			return Pricing{}, policyError(field+".rate", "%s", err.Error())
		}
		schedule, err := normalizeSchedule(field+".schedule", item.Schedule)
		if err != nil {
			return Pricing{}, err
		}
		out.ModelRates = append(out.ModelRates, ModelRate{ID: id, Models: models, Rate: rate, Schedule: schedule})
	}
	out.ModelRates = namesFirst(out.ModelRates)
	return out, nil
}

// NormalizeOwnerPricing 校验门户用户给自己一把 Key 或一个 Key 模板定的倍率。它从原价算起，
// 不叠在账号的倍率上，所以只写了个别模型时，其余模型的 1 要写明；零值表示没有另定。
func NormalizeOwnerPricing(pricing Pricing) (Pricing, error) {
	out, err := NormalizePricing(pricing)
	if err != nil {
		return Pricing{}, err
	}
	if out.Rate == nil && len(out.ModelRates) > 0 {
		rate := DefaultBillingRate
		out.Rate = &rate
	}
	return out, nil
}

// namesFirst 把写着模型名的条目排到只写着一类模型的前面，各自保持原来的先后：越具体的
// 越优先。
func namesFirst(rates []ModelRate) []ModelRate {
	onlyGroups := func(item ModelRate) bool {
		return !slices.ContainsFunc(item.Models, func(model string) bool { return !isModelGroup(model) })
	}
	slices.SortStableFunc(rates, func(a, b ModelRate) int {
		switch {
		case onlyGroups(a) == onlyGroups(b):
			return 0
		case onlyGroups(b):
			return -1
		default:
			return 1
		}
	})
	return rates
}

// DecodePricing 解析 pricing 列。空值与 "{}" 表示这一层没有设倍率。
func DecodePricing(raw string) (Pricing, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" || raw == "null" {
		return Pricing{}, nil
	}
	var pricing Pricing
	if err := json.Unmarshal([]byte(raw), &pricing); err != nil {
		return Pricing{}, fmt.Errorf("%w: decode pricing: %v", ErrInvalidAccessPolicy, err)
	}
	return pricing, nil
}

// EncodePricing 序列化倍率；没有设存为 "{}"。
func EncodePricing(pricing Pricing) string {
	if pricing.IsZero() {
		return "{}"
	}
	data, err := json.Marshal(pricing)
	if err != nil {
		return "{}"
	}
	return string(data)
}
