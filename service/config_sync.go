package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
)

const configSyncInterval = 3 * time.Second

// StartConfigSync watches committed configuration revisions in the shared DB.
// A revision read during startup is deliberately reloaded on the first tick.
func StartConfigSync(ctx context.Context) {
	model.EnableConfigRevisionPublishing()
	reloads := map[string]func() error{
		model.ConfigTopicOptions:  model.ReloadOptionsFromDatabase,
		model.ConfigTopicChannels: model.ReloadChannelCache,
		model.ConfigTopicModels: func() error {
			model.InvalidatePricingCache()
			return nil
		},
	}
	gopool.Go(func() {
		ticker := time.NewTicker(configSyncInterval)
		defer ticker.Stop()
		seen := make(map[string]int64, len(reloads))
		failures := make(map[string]string)
		report := func(topic string, err error) {
			if err == nil {
				delete(failures, topic)
				return
			}
			if failures[topic] != err.Error() {
				common.SysError(common.LogText("configuration sync for %s failed: %v", topic, err))
				failures[topic] = err.Error()
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				revisions, err := model.GetConfigRevisions(ctx)
				report("revisions", err)
				if err != nil {
					continue
				}
				for _, revision := range revisions {
					reload := reloads[revision.Topic]
					if reload == nil || seen[revision.Topic] == revision.Revision {
						continue
					}
					err := reload()
					report(revision.Topic, err)
					if err == nil {
						seen[revision.Topic] = revision.Revision
					}
				}
			}
		}
	})
}
