package codex

import (
	"encoding/json"
	"fmt"
)

// RateLimitWindow is one metered usage window (used percent and reset time).
type RateLimitWindow struct {
	UsedPercent        int32  `json:"usedPercent"`
	WindowDurationMins *int64 `json:"windowDurationMins"`
	ResetsAt           *int64 `json:"resetsAt"`
}

// CreditsSnapshot describes the account's prepaid-credit state.
type CreditsSnapshot struct {
	Balance    *string `json:"balance"`
	HasCredits bool    `json:"hasCredits"`
	Unlimited  bool    `json:"unlimited"`
}

// RateLimitSnapshot is the backward-compatible single-bucket quota view.
type RateLimitSnapshot struct {
	LimitID              *string          `json:"limitId"`
	LimitName            *string          `json:"limitName"`
	NormalModelSlug      *string          `json:"normalModelSlug"`
	PlanType             *string          `json:"planType"`
	Primary              *RateLimitWindow `json:"primary"`
	Secondary            *RateLimitWindow `json:"secondary"`
	Credits              *CreditsSnapshot `json:"credits"`
	SpendControlReached  *bool            `json:"spendControlReached"`
	RateLimitReachedType *string          `json:"rateLimitReachedType"`
}

// RateLimitResetCreditsSummary reports how many manual rate-limit resets remain.
type RateLimitResetCreditsSummary struct {
	AvailableCount int64                  `json:"availableCount"`
	Credits        []RateLimitResetCredit `json:"credits"`
}

type RateLimitResetCredit struct {
	ExpiresAt *int64 `json:"expiresAt"`
	Status    string `json:"status"`
}

// AccountRateLimits is the account quota/rate-limit response from the app-server.
type AccountRateLimits struct {
	AccountID             *string                       `json:"accountId"`
	OrdinaryUsageAllowed  *bool                         `json:"ordinaryUsageAllowed"`
	RateLimits            RateLimitSnapshot             `json:"rateLimits"`
	RateLimitResetCredits *RateLimitResetCreditsSummary `json:"rateLimitResetCredits"`
}

// ReadAccountRateLimits reads the account quota/rate-limit state from the local app-server.
func ReadAccountRateLimits() (AccountRateLimits, error) {
	p, err := newProcess()
	if err != nil {
		return AccountRateLimits{}, err
	}
	defer p.close()

	raw, err := p.request("account/rateLimits/read", map[string]any{})
	if err != nil {
		return AccountRateLimits{}, fmt.Errorf("查询限流配额失败：%w", err)
	}
	var result AccountRateLimits
	if err := json.Unmarshal(raw, &result); err != nil {
		return AccountRateLimits{}, fmt.Errorf("解析限流配额失败：%w", err)
	}
	return result, nil
}
