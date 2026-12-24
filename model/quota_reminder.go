package model

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const quotaReminderMarkTTL = 30 * 24 * time.Hour

// quotaReminderMarks stores low-balance reminder marks by reminder key when
// Redis is disabled.
var quotaReminderMarks = localReminderStore{marks: make(map[string]time.Time)}

type localReminderStore struct {
	mu        sync.Mutex
	marks     map[string]time.Time
	nextSweep time.Time
}

// Match Redis expiry even on a quiet instance. Reclaim old subscription
// periods lazily, at most once an hour, without a goroutine per reminder.
func (s *localReminderStore) claim(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !now.Before(s.nextSweep) {
		for k, expires := range s.marks {
			if !now.Before(expires) {
				delete(s.marks, k)
			}
		}
		s.nextSweep = now.Add(time.Hour)
	}
	if now.Before(s.marks[key]) {
		return false
	}
	s.marks[key] = now.Add(quotaReminderMarkTTL)
	return true
}

func (s *localReminderStore) clear(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.marks, key)
}

func (s *localReminderStore) marked(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Now().Before(s.marks[key])
}

func quotaReminderKey(userId int) string {
	return fmt.Sprintf("quota_reminded:%d", userId)
}

// 键里带上重置时间，订阅进入新周期后自动重新提醒。
func subscriptionQuotaReminderKey(sub *UserSubscription) string {
	return fmt.Sprintf("quota_reminded:subscription:%d:%d", sub.Id, sub.LastResetTime)
}

func claimQuotaReminder(key string, below bool) (bool, error) {
	if !below {
		return false, clearQuotaReminder(key)
	}
	if !common.RedisEnabled {
		return quotaReminderMarks.claim(key, time.Now()), nil
	}
	return common.RDB.SetNX(context.Background(), key, 1, quotaReminderMarkTTL).Result()
}

func clearQuotaReminder(key string) error {
	if !common.RedisEnabled {
		quotaReminderMarks.clear(key)
		return nil
	}
	return common.RDB.Del(context.Background(), key).Err()
}

// ClaimSubscriptionQuotaReminder 按数据库里的最新用量判断订阅是否低于阈值，
// 每次跌破只有第一个调用返回 due=true，并发请求一起跌破时也不会漏掉。
// 返回的 sub 用于展示剩余额度，以及发送失败时清除标记。
func ClaimSubscriptionQuotaReminder(subscriptionId int, threshold float64) (sub *UserSubscription, due bool, err error) {
	sub = &UserSubscription{}
	if err = DB.Select("id", "amount_total", "amount_used", "last_reset_time").
		Where("id = ?", subscriptionId).First(sub).Error; err != nil {
		return nil, false, err
	}
	if sub.AmountTotal <= 0 {
		return sub, false, nil
	}
	due, err = claimQuotaReminder(subscriptionQuotaReminderKey(sub), float64(sub.AmountTotal-sub.AmountUsed) < threshold)
	return sub, due, err
}

// ClearSubscriptionQuotaReminder 清除订阅的提醒标记，下次扣费时重新提醒。
func ClearSubscriptionQuotaReminder(sub *UserSubscription) error {
	return clearQuotaReminder(subscriptionQuotaReminderKey(sub))
}

// GetSettledUserQuota returns the wallet balance after settlement. When Redis
// is enabled the cache is updated synchronously by quota mutations; when Redis
// is disabled and batch updates are enabled, pending unflushed deltas are added
// to the database balance so the reminder check sees the settled amount.
func GetSettledUserQuota(userId int) (int, error) {
	if common.RedisEnabled {
		return GetUserQuota(userId, false)
	}
	if !common.BatchUpdateEnabled {
		return GetUserQuota(userId, true)
	}
	walletBatchFlush.RLock()
	defer walletBatchFlush.RUnlock()
	quota, err := GetUserQuota(userId, true)
	if err != nil {
		return 0, err
	}
	return quota + pendingBatchUpdateDelta(BatchUpdateTypeUserQuota, userId), nil
}

// ClaimWalletQuotaReminder updates the low-balance reminder latch for userId.
// While below is true, only the first call of a drop returns true; calls with
// below false clear the latch so the next drop reminds again. With Redis, all
// nodes share the latch.
func ClaimWalletQuotaReminder(userId int, below bool) (bool, error) {
	return claimQuotaReminder(quotaReminderKey(userId), below)
}

// ClearWalletQuotaReminder clears the low-balance reminder latch for userId.
func ClearWalletQuotaReminder(userId int) error {
	return clearQuotaReminder(quotaReminderKey(userId))
}

// rearmWalletQuotaReminderIfRecovered clears a user's reminder latch after a
// credit lifts the wallet balance back to or above the reminder threshold.
// Credits that keep the balance below the threshold leave the latch in place.
func rearmWalletQuotaReminderIfRecovered(userId int) {
	if userId <= 0 {
		return
	}
	if !common.RedisEnabled {
		if !quotaReminderMarks.marked(quotaReminderKey(userId)) {
			return
		}
	} else {
		exists, err := common.RDB.Exists(context.Background(), quotaReminderKey(userId)).Result()
		if err != nil || exists == 0 {
			return
		}
	}
	balance, err := GetSettledUserQuota(userId)
	if err != nil {
		return
	}
	threshold := float64(common.QuotaRemindThreshold)
	if setting, settingErr := GetUserSetting(userId, false); settingErr == nil && setting.QuotaWarningThreshold != 0 {
		threshold = setting.QuotaWarningThreshold
	}
	if float64(balance) >= threshold {
		if err := ClearWalletQuotaReminder(userId); err != nil {
			common.SysLog(common.LogText("failed to clear the quota reminder mark of user %d: %s", userId, err.Error()))
		}
	}
}
