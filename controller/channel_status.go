package controller

import (
	"net/http"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	channelstatus "github.com/QuantumNous/new-api/pkg/channel_status"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type channelStatusTargetResponse struct {
	channelstatus.TargetStatus
	Vendor         string                      `json:"vendor,omitempty"`
	EffectiveRatio float64                     `json:"effective_ratio"`
	History        channelstatus.TargetHistory `json:"history"`
}

type channelStatusGroupResponse struct {
	channelstatus.TargetStatus
	Vendor         string                     `json:"vendor,omitempty"`
	EffectiveRatio float64                    `json:"effective_ratio"`
	History        channelstatus.GroupHistory `json:"history"`
}

func GetChannelStatus(c *gin.Context) {
	scope := c.Query("scope")
	if scope != "" && scope != "group" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	historyWindow := c.DefaultQuery("history_window", "1h")
	windowSeconds := channelstatus.DefaultHistoryWindowSeconds
	switch historyWindow {
	case "30m":
		windowSeconds = 30 * 60
	case "1h":
	case "6h":
		windowSeconds = 6 * 60 * 60
	case "24h":
		windowSeconds = 24 * 60 * 60
	default:
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	asOf := time.Now()
	targets, err := channelstatus.LoadTargets()
	if err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service status is unavailable"))
		return
	}
	userGroup, err := model.GetUserGroup(c.GetInt("id"), false)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Failed to load user groups"))
		return
	}
	if scope == "group" {
		getChannelStatusByGroup(c, userGroup, targets, asOf)
		return
	}

	modelsByGroup := make(map[string][]string)
	statuses := make([]channelStatusTargetResponse, 0, len(targets))
	updatedAt := int64(0)
	for _, target := range targets {
		if !service.IsUserSelectableGroup(userGroup, target.Group) {
			continue
		}
		models, exists := modelsByGroup[target.Group]
		if !exists {
			models = model.GetGroupEnabledModels(target.Group)
			modelsByGroup[target.Group] = models
		}
		if !slices.Contains(models, target.Model) {
			continue
		}
		status, err := channelstatus.GetTargetStatus(c.Request.Context(), target)
		if err != nil {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service status data is unavailable"))
			return
		}
		history, err := channelstatus.GetTargetHistory(c.Request.Context(), target, windowSeconds, asOf)
		if err != nil {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service status data is unavailable"))
			return
		}
		statuses = append(statuses, channelStatusTargetResponse{
			TargetStatus:   status,
			Vendor:         target.Vendor,
			EffectiveRatio: service.GetUserGroupRatio(userGroup, target.Group),
			History:        history,
		})
		updatedAt = max(updatedAt, status.ObservedAt, status.RequestStartedAt)
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"updated_at":     updatedAt,
			"history_window": historyWindow,
			"targets":        statuses,
		},
	})
}

func getChannelStatusByGroup(c *gin.Context, userGroup string, targets []channelstatus.Target, asOf time.Time) {
	groups := make([]channelstatus.Target, 0, len(targets))
	probeModels := make(map[string][]string, len(targets))
	for _, target := range targets {
		if _, exists := probeModels[target.Group]; !exists {
			groups = append(groups, target)
		}
		probeModels[target.Group] = append(probeModels[target.Group], target.Model)
	}
	statuses := make([]channelStatusGroupResponse, 0, len(groups))
	updatedAt := int64(0)
	for _, group := range groups {
		if !service.IsUserSelectableGroup(userGroup, group.Group) {
			continue
		}
		enabled := model.GetGroupEnabledModels(group.Group)
		if len(enabled) == 0 {
			continue
		}
		configured := probeModels[group.Group]
		configured = slices.DeleteFunc(configured, func(model string) bool {
			return !slices.Contains(enabled, model)
		})
		fallbackModel := ""
		if len(configured) > 0 {
			fallbackModel = configured[0]
		}
		history, err := channelstatus.GetGroupHistory(c.Request.Context(), group.Group, configured, asOf)
		if err != nil {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service status data is unavailable"))
			return
		}
		// Preserve the observation when a requested model is no longer public
		// in this group, while limiting model labels to routable names.
		for _, samples := range [][]channelstatus.Sample{history.Observations, history.RealSamples} {
			for i := range samples {
				if slices.Contains(enabled, samples[i].Model) {
					continue
				}
				matched := ratio_setting.RoutingMatchModelName(samples[i].Model)
				samples[i].Model = ""
				if slices.Contains(enabled, matched) {
					samples[i].Model = matched
				}
			}
		}
		status := history.LatestStatus(group.Group, fallbackModel)
		statuses = append(statuses, channelStatusGroupResponse{
			TargetStatus:   status,
			Vendor:         group.Vendor,
			EffectiveRatio: service.GetUserGroupRatio(userGroup, group.Group),
			History:        history,
		})
		updatedAt = max(updatedAt, status.ObservedAt, status.RequestStartedAt)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"updated_at": updatedAt,
			"targets":    statuses,
		},
	})
}
