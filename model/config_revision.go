package model

import (
	"context"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ConfigTopicOptions  = "options"
	ConfigTopicChannels = "channels"
	ConfigTopicModels   = "models"
)

type ConfigRevision struct {
	Topic    string `gorm:"type:varchar(32);primaryKey"`
	Revision int64  `gorm:"not null"`
}

var configSyncStarted atomic.Bool

func EnableConfigRevisionPublishing() {
	configSyncStarted.Store(true)
}

// PublishConfigChange signals a committed write. The full periodic reload
// covers older nodes and writes made while the revision store is unavailable.
func PublishConfigChange(topic string) {
	if !configSyncStarted.Load() {
		return
	}
	if err := bumpConfigRevision(DB, topic); err != nil {
		common.SysError(common.LogText("failed to publish config revision for %s: %v", topic, err))
	}
}

func bumpConfigRevision(db *gorm.DB, topic string) error {
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "topic"}},
		DoUpdates: clause.Assignments(map[string]any{"revision": gorm.Expr("? + ?", clause.Column{Table: clause.CurrentTable, Name: "revision"}, 1)}),
	}).Create(&ConfigRevision{Topic: topic, Revision: 1}).Error
}

func GetConfigRevisions(ctx context.Context) ([]ConfigRevision, error) {
	var revisions []ConfigRevision
	err := DB.WithContext(ctx).Find(&revisions).Error
	return revisions, err
}

func ReloadAfterChannelChange() {
	PublishConfigChange(ConfigTopicChannels)
	InitChannelCache()
}
