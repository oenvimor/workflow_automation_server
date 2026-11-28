package codex

import (
	"encoding/json"
	"fmt"
)

// UsageSummary is the account-wide token usage summary returned by the app-server.
type UsageSummary struct {
	CurrentStreakDays     *int64 `json:"currentStreakDays"`
	LifetimeTokens        *int64 `json:"lifetimeTokens"`
	LongestRunningTurnSec *int64 `json:"longestRunningTurnSec"`
	LongestStreakDays     *int64 `json:"longestStreakDays"`
	PeakDailyTokens       *int64 `json:"peakDailyTokens"`
}

// UsageDailyBucket is one day of account token activity.
type UsageDailyBucket struct {
	StartDate string `json:"startDate"`
	Tokens    int64  `json:"tokens"`
}

// AccountUsage is the account-wide token usage response from the app-server.
type AccountUsage struct {
	DailyUsageBuckets []UsageDailyBucket `json:"dailyUsageBuckets"`
	Summary           UsageSummary       `json:"summary"`
}

// ReadAccountUsage reads account-wide token usage from the local app-server. It must not pass a
// threadId: the app-server treats that parameter as "read this thread's usage instead of
// account-wide activity", and returns all-null data when the thread's billing route is unavailable.
func ReadAccountUsage() (AccountUsage, error) {
	p, err := newProcess()
	if err != nil {
		return AccountUsage{}, err
	}
	defer p.close()

	raw, err := p.request("account/usage/read", map[string]any{})
	if err != nil {
		return AccountUsage{}, fmt.Errorf("查询账户用量失败：%w", err)
	}
	var result AccountUsage
	if err := json.Unmarshal(raw, &result); err != nil {
		return AccountUsage{}, fmt.Errorf("解析账户用量失败：%w", err)
	}
	return result, nil
}
