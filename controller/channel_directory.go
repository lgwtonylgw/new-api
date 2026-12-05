package controller

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func parseChannelDirectoryFilter(c *gin.Context) (*int, bool) {
	value, present := c.GetQuery("directory_id")
	if !present {
		return nil, true
	}
	id, err := strconv.Atoi(value)
	if err != nil || id < 0 {
		common.ApiErrorT(c, "Invalid channel directory")
		return nil, false
	}
	return &id, true
}

func ListChannelDirectories(c *gin.Context) {
	directories, err := model.ListChannelDirectories()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, directories)
}

func SaveChannelDirectory(c *gin.Context) {
	id := 0
	if value := c.Param("directory_id"); value != "" {
		var err error
		id, err = strconv.Atoi(value)
		if err != nil || id <= 0 {
			common.ApiErrorT(c, "Invalid channel directory")
			return
		}
	}
	var request struct {
		Name string `json:"name" binding:"required,max=100"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorT(c, "Invalid channel directory name")
		return
	}
	directory, err := model.SaveChannelDirectory(id, request.Name)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "channel.directory.save", map[string]any{"directory_id": directory.Id, "name": directory.Name})
	common.ApiSuccess(c, directory)
}

func DeleteChannelDirectory(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("directory_id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid channel directory")
		return
	}
	if err := model.DeleteChannelDirectory(id); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "channel.directory.delete", map[string]any{"directory_id": id})
	common.ApiSuccess(c, nil)
}

func MoveChannelsToDirectory(c *gin.Context) {
	var request struct {
		IDs         []int `json:"ids" binding:"required,min=1,max=500,dive,gt=0"`
		DirectoryID *int  `json:"directory_id" binding:"required,gte=0"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorT(c, "Invalid channel directory assignment")
		return
	}

	directoryID := request.DirectoryID
	if *directoryID == 0 {
		directoryID = nil
	}
	if err := model.MoveChannelsToDirectory(request.IDs, directoryID); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "channel.directory.move", map[string]any{"directory_id": directoryID, "ids": request.IDs})
	common.ApiSuccess(c, nil)
}
