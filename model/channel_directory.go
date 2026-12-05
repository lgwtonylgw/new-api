package model

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
)

type ChannelDirectory struct {
	Id   int    `json:"id"`
	Name string `json:"name" gorm:"type:varchar(100);not null;uniqueIndex"`
}

var (
	ErrChannelDirectoryName     = errors.New("Enter a directory name of 1 to 100 characters")
	ErrChannelDirectoryExists   = errors.New("A channel directory with this name already exists")
	ErrChannelDirectoryMissing  = errors.New("Channel directory not found")
	ErrDirectoryChannelsMissing = errors.New("One or more selected channels no longer exist")
)

func ListChannelDirectories() ([]ChannelDirectory, error) {
	directories := make([]ChannelDirectory, 0)
	err := DB.Order("name ASC, id ASC").Find(&directories).Error
	return directories, err
}

func SaveChannelDirectory(id int, name string) (*ChannelDirectory, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return nil, ErrChannelDirectoryName
	}
	dir := ChannelDirectory{Id: id, Name: name}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if id != 0 {
			if err := lockChannelDirectory(tx, id); err != nil {
				return err
			}
		}
		var existing int64
		if err := tx.Model(&ChannelDirectory{}).Where("name = ? AND id <> ?", name, id).Count(&existing).Error; err != nil {
			return err
		}
		if existing > 0 {
			return ErrChannelDirectoryExists
		}
		if id == 0 {
			return tx.Create(&dir).Error
		}
		return tx.Model(&ChannelDirectory{}).Where("id = ?", id).Update("name", name).Error
	})
	if err != nil {
		// The unique index also covers simultaneous creates and renames.
		var existing int64
		if DB.Model(&ChannelDirectory{}).Where("name = ? AND id <> ?", name, id).Count(&existing).Error == nil && existing > 0 {
			return nil, ErrChannelDirectoryExists
		}
		return nil, err
	}
	return &dir, nil
}

func DeleteChannelDirectory(id int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockChannelDirectory(tx, id); err != nil {
			return err
		}
		if err := tx.Table(tx.NamingStrategy.TableName("Channel")).Where("directory_id = ?", id).Update("directory_id", nil).Error; err != nil {
			return err
		}
		return tx.Delete(&ChannelDirectory{}, id).Error
	})
}

func MoveChannelsToDirectory(ids []int, directoryID *int) error {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	return DB.Transaction(func(tx *gorm.DB) error {
		if directoryID != nil {
			if err := lockChannelDirectory(tx, *directoryID); err != nil {
				return err
			}
		}
		var existing []int
		if err := lockForUpdate(tx.Model(&Channel{})).Where("id IN ?", ids).Order("id").Pluck("id", &existing).Error; err != nil {
			return err
		}
		if len(existing) != len(ids) {
			return ErrDirectoryChannelsMissing
		}
		return setChannelDirectory(tx, ids, directoryID)
	})
}

func lockChannelDirectory(tx *gorm.DB, id int) error {
	err := lockForUpdate(tx).Select("id").First(&ChannelDirectory{}, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrChannelDirectoryMissing
	}
	return err
}

func setChannelDirectory(tx *gorm.DB, ids []int, directoryID *int) error {
	return tx.Table(tx.NamingStrategy.TableName("Channel")).Where("id IN ?", ids).Update("directory_id", directoryID).Error
}

func ApplyChannelDirectoryFilter(query *gorm.DB, id *int) *gorm.DB {
	if id == nil {
		return query
	}
	if *id == 0 {
		return query.Where("directory_id IS NULL")
	}
	return query.Where("directory_id = ?", *id)
}
