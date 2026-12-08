package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestChannelDirectoryDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{
				NamingStrategy: schema.NamingStrategy{TablePrefix: "directory_test_"},
			})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			oldDB, oldDialect := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			t.Cleanup(func() {
				DB = oldDB
				common.SetMainDatabaseType(oldDialect)
				assert.NoError(t, db.Migrator().DropTable(&Ability{}, &Channel{}, &ChannelDirectory{}))
				assert.NoError(t, sqlDB.Close())
			})
			var version string
			versionSQL := "SELECT version()"
			if dialect == "sqlite" {
				versionSQL = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
			t.Logf("database version: %s", version)

			// Exercise a fresh directory schema, then upgrade a channel schema
			// with the directory column removed and a pre-existing channel.
			require.NoError(t, db.AutoMigrate(&Channel{}, &ChannelDirectory{}))
			migrator := db.Migrator()
			require.True(t, migrator.HasColumn(&Channel{}, "DirectoryID"))
			require.NoError(t, migrator.DropIndex(&Channel{}, "DirectoryID"))
			require.NoError(t, migrator.DropColumn(&Channel{}, "DirectoryID"))
			require.NoError(t, migrator.DropTable(&ChannelDirectory{}))
			require.NoError(t, db.Table(db.NamingStrategy.TableName("Channel")).Create(map[string]any{
				"name": "legacy", "key": "existing-key", "group": "billing", "tag": "existing-tag",
			}).Error)
			for range 2 {
				require.NoError(t, db.AutoMigrate(&Channel{}, &ChannelDirectory{}))
			}
			require.NoError(t, db.AutoMigrate(&Ability{}))

			var legacy Channel
			require.NoError(t, db.Where("name = ?", "legacy").First(&legacy).Error)
			assert.Nil(t, legacy.DirectoryID)
			assert.Equal(t, "existing-key", legacy.Key)
			assert.Equal(t, "billing", legacy.Group)
			require.NotNil(t, legacy.Tag)
			assert.Equal(t, "existing-tag", *legacy.Tag)
			assert.True(t, migrator.HasIndex(&Channel{}, "DirectoryID"))

			directory, err := SaveChannelDirectory(0, " SuperGPT ")
			require.NoError(t, err)
			assert.Equal(t, "SuperGPT", directory.Name)
			_, err = SaveChannelDirectory(0, "SuperGPT")
			assert.ErrorIs(t, err, ErrChannelDirectoryExists)
			otherDir, err := SaveChannelDirectory(0, "Other relay")
			require.NoError(t, err)
			next := Channel{Name: "new channel", Key: "new-key"}
			require.NoError(t, db.Create(&next).Error)

			require.ErrorIs(t, MoveChannelsToDirectory([]int{legacy.Id, next.Id + 100}, &directory.Id), ErrDirectoryChannelsMissing)
			require.NoError(t, db.First(&legacy, legacy.Id).Error)
			assert.Nil(t, legacy.DirectoryID)
			ids := []int{legacy.Id, next.Id, next.Id}
			require.NoError(t, MoveChannelsToDirectory(ids, &directory.Id))
			require.NoError(t, MoveChannelsToDirectory(ids, &directory.Id))

			var inDirectory []Channel
			require.NoError(t, ApplyChannelDirectoryFilter(db.Model(&Channel{}), &directory.Id).Order("id").Find(&inDirectory).Error)
			require.Len(t, inDirectory, 2)
			require.Equal(t, legacy.Id, inDirectory[0].Id)
			assert.Equal(t, "billing", inDirectory[0].Group)
			assert.Equal(t, legacy.Tag, inDirectory[0].Tag)
			require.NoError(t, db.Model(&Channel{}).Where("id = ?", legacy.Id).Updates(Channel{
				Name: "edited", DirectoryID: &otherDir.Id,
			}).Error)
			require.NoError(t, db.First(&legacy, legacy.Id).Error)
			assert.Equal(t, "edited", legacy.Name)
			require.NotNil(t, legacy.DirectoryID)
			assert.Equal(t, directory.Id, *legacy.DirectoryID)

			clone := legacy
			clone.Id = 0
			clone.Name = "directory copy"
			clone.Models = "gpt-4.1"
			require.NoError(t, clone.Insert())
			var savedCopy Channel
			require.NoError(t, ApplyChannelDirectoryFilter(db.Model(&Channel{}), &directory.Id).First(&savedCopy, clone.Id).Error)
			assert.Equal(t, clone.Group, savedCopy.Group)
			assert.Equal(t, clone.Tag, savedCopy.Tag)
			var routingAbility Ability
			require.NoError(t, db.Where("channel_id = ?", clone.Id).First(&routingAbility).Error)
			assert.Equal(t, clone.Models, routingAbility.Model)

			renamed, err := SaveChannelDirectory(directory.Id, "Renamed")
			require.NoError(t, err)
			assert.Equal(t, directory.Id, renamed.Id)
			assert.Equal(t, "Renamed", renamed.Name)
			require.NoError(t, DeleteChannelDirectory(directory.Id))
			require.ErrorIs(t, MoveChannelsToDirectory([]int{legacy.Id}, &directory.Id), ErrChannelDirectoryMissing)
			var unfiled []Channel
			require.NoError(t, ApplyChannelDirectoryFilter(db.Model(&Channel{}), common.GetPointer(0)).Find(&unfiled).Error)
			assert.Len(t, unfiled, 3)
			directories, err := ListChannelDirectories()
			require.NoError(t, err)
			assert.Equal(t, []ChannelDirectory{*otherDir}, directories)

			batch := []Channel{
				{Name: "batch channel A", Key: "fixture-a", Group: "default", Models: "batch-model"},
				{Name: "batch channel B", Key: "fixture-b", Group: "default", Models: "batch-model"},
			}
			require.ErrorIs(t, BatchInsertChannels(batch, &directory.Id), ErrChannelDirectoryMissing)
			var rejectedCount int64
			require.NoError(t, db.Model(&Channel{}).Where("name IN ?", []string{batch[0].Name, batch[1].Name}).Count(&rejectedCount).Error)
			assert.Zero(t, rejectedCount)
			require.NoError(t, BatchInsertChannels(batch, &otherDir.Id))
			var assigned []Channel
			require.NoError(t, ApplyChannelDirectoryFilter(db.Model(&Channel{}), &otherDir.Id).Order("id").Find(&assigned).Error)
			require.Len(t, assigned, 2)
			assert.Equal(t, batch[0].Name, assigned[0].Name)
			assert.Equal(t, batch[1].Name, assigned[1].Name)
			var batchAbilities []Ability
			require.NoError(t, db.Where("model = ?", "batch-model").Order("channel_id").Find(&batchAbilities).Error)
			require.Len(t, batchAbilities, 2)
			assert.Equal(t, assigned[0].Id, batchAbilities[0].ChannelId)
			assert.Equal(t, assigned[1].Id, batchAbilities[1].ChannelId)
		})
	}
}
