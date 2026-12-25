package model

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"sync/atomic"
)

func TestPerformanceOptionsReloadTogether(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&Option{}))
	previousDB, previousOptions := DB, common.OptionMap
	original := performance_setting.GetPerformanceSettingSnapshot()
	previous, err := config.ConfigToMap(&original)
	require.NoError(t, err)
	DB, common.OptionMap = db, map[string]string{}
	t.Cleanup(func() {
		DB, common.OptionMap = previousDB, previousOptions
		require.NoError(t, performance_setting.UpdateFromMap(previous))
		require.NoError(t, conn.Close())
	})
	first := map[string]string{"channel_alert_enabled": "true", "monitor_telegram_bot_token": "first", "monitor_telegram_chat_id": "-1"}
	second := map[string]string{"channel_alert_enabled": "false", "monitor_telegram_bot_token": "second", "monitor_telegram_chat_id": "-2"}
	require.NoError(t, performance_setting.UpdateFromMap(first))
	var mixed atomic.Bool
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			default:
				s := performance_setting.GetPerformanceSettingSnapshot()
				if !(s.ChannelAlertEnabled && s.MonitorTelegramBotToken == "first" && s.MonitorTelegramChatID == "-1") &&
					!(!s.ChannelAlertEnabled && s.MonitorTelegramBotToken == "second" && s.MonitorTelegramChatID == "-2") {
					mixed.Store(true)
					return
				}
			}
		}
	}()
	defer func() { close(done); <-stopped; require.False(t, mixed.Load()) }()
	for _, values := range []map[string]string{second, first, second} {
		for key, value := range values {
			require.NoError(t, db.Save(&Option{Key: "performance_setting." + key, Value: value}).Error)
		}
		require.NoError(t, ReloadOptionsFromDatabase())
		s := performance_setting.GetPerformanceSettingSnapshot()
		require.Equal(t, values["monitor_telegram_chat_id"], s.MonitorTelegramChatID)
		require.Equal(t, values["monitor_telegram_bot_token"], s.MonitorTelegramBotToken)
		require.Equal(t, values["channel_alert_enabled"] == "true", s.ChannelAlertEnabled)
	}
}

func TestConfigRevisionSharedBetweenConnections(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "config.db")
	writer, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	reader, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	for _, connection := range []*gorm.DB{writer, reader} {
		conn, err := connection.DB()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, conn.Close()) })
	}
	require.NoError(t, writer.AutoMigrate(&ConfigRevision{}))
	require.NoError(t, bumpConfigRevision(writer, ConfigTopicOptions))
	require.NoError(t, bumpConfigRevision(reader, ConfigTopicOptions))
	require.NoError(t, bumpConfigRevision(writer, ConfigTopicChannels))

	var revisions []ConfigRevision
	require.NoError(t, reader.WithContext(context.Background()).Order("topic").Find(&revisions).Error)
	require.Equal(t, []ConfigRevision{{Topic: ConfigTopicChannels, Revision: 1}, {Topic: ConfigTopicOptions, Revision: 2}}, revisions)
}

func TestConfigRevisionAfterPasskeyAndChannelKeyWrites(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	connection, err := db.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&ConfigRevision{}, &Channel{}, &Option{}, &PasskeyCredential{}))
	previousDB, previousType := DB, common.MainDatabaseType()
	previousPublishing := configSyncStarted.Swap(true)
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.OptionMapRWMutex.Lock()
	previousOptions, previousServerAddress := common.OptionMap, system_setting.ServerAddress
	passkeySettings := system_setting.GetPasskeySettings()
	previousPasskeys := *passkeySettings
	common.OptionMap = make(map[string]string)
	system_setting.ServerAddress = "https://api.example.test"
	*passkeySettings = system_setting.PasskeySettings{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		configSyncStarted.Store(previousPublishing)
		DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.OptionMapRWMutex.Lock()
		common.OptionMap, system_setting.ServerAddress = previousOptions, previousServerAddress
		*passkeySettings = previousPasskeys
		common.OptionMapRWMutex.Unlock()
		require.NoError(t, connection.Close())
	})

	values := map[string]string{"passkey.origins": "https://api.example.test,https://console.example.test"}
	_, err = UpdatePasskeyDomainOptions(values, true, "")
	require.NoError(t, err)
	revisions, err := GetConfigRevisions(context.Background())
	require.NoError(t, err)
	require.Empty(t, revisions, "preview must not publish a revision")

	_, err = UpdatePasskeyDomainOptions(values, false, "")
	require.NoError(t, err)
	channel := Channel{Name: "test", Key: "old"}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, UpdateChannelKey(channel.Id, "new"))
	require.NoError(t, UpdateChannelKey(channel.Id+1, "missing"))
	var saved Channel
	require.NoError(t, db.First(&saved, channel.Id).Error)
	require.Equal(t, "new", saved.Key)

	revisions, err = GetConfigRevisions(context.Background())
	require.NoError(t, err)
	require.ElementsMatch(t, []ConfigRevision{{Topic: ConfigTopicChannels, Revision: 1}, {Topic: ConfigTopicOptions, Revision: 1}}, revisions)
}
