package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	userusecase "github.com/WuKongIM/WuKongIM/internal/usecase/user"
	"github.com/gin-gonic/gin"
)

// flexibleUint64 decodes unsigned 64-bit identifiers encoded as either a JSON
// integer or a JSON decimal string so JavaScript and typed HTTP clients both work.
type flexibleUint64 uint64

func (f *flexibleUint64) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = 0
		return nil
	}
	if trimmed[0] == '"' {
		var raw string
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return err
		}
		raw = strings.TrimSpace(raw)
		if raw == "" {
			*f = 0
			return nil
		}
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return err
		}
		*f = flexibleUint64(v)
		return nil
	}
	var v uint64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	*f = flexibleUint64(v)
	return nil
}

type deviceQuitRequest struct {
	UID        string         `json:"uid"`
	DeviceFlag *int           `json:"device_flag,omitempty"`
	DeviceID   string         `json:"device_id,omitempty"`
	SessionID  flexibleUint64 `json:"session_id,omitempty"`
	Reason     string         `json:"reason,omitempty"`
	ReasonCode *int           `json:"reason_code,omitempty"`
}

type systemUIDsRequest struct {
	UIDs []string `json:"uids"`
}

func (s *Server) registerUserRoutes() {
	if s == nil || s.engine == nil {
		return
	}
	s.engine.POST("/user/token", s.handleUpdateToken)
	s.engine.POST("/user/device_quit", s.handleDeviceQuit)
	s.engine.POST("/user/onlinestatus", s.handleOnlineStatus)
	s.engine.POST("/user/systemuids_add", s.handleSystemUIDsAdd)
	s.engine.POST("/user/systemuids_remove", s.handleSystemUIDsRemove)
	s.engine.GET("/user/systemuids", s.handleSystemUIDsGet)
	s.engine.POST("/user/systemuids_add_to_cache", s.handleSystemUIDsAddToCache)
	s.engine.POST("/user/systemuids_remove_from_cache", s.handleSystemUIDsRemoveFromCache)
}

func (s *Server) handleDeviceQuit(c *gin.Context) {
	var req deviceQuitRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeJSONError(c, "数据格式有误！")
		return
	}
	if len(req.Reason) > userusecase.MaxKickReasonBytes {
		writeJSONError(c, "reason长度超出限制！")
		return
	}
	if req.DeviceID != "" && strings.TrimSpace(req.DeviceID) == "" {
		writeJSONError(c, "device_id不能为空白！")
		return
	}
	deviceID := strings.TrimSpace(req.DeviceID)
	if len(deviceID) > userusecase.MaxDeviceIDBytes {
		writeJSONError(c, "device_id长度超出限制！")
		return
	}
	sessionID := uint64(req.SessionID)
	if deviceID != "" && sessionID != 0 {
		writeJSONError(c, "device_id和session_id不能同时指定！")
		return
	}
	var reasonCode uint8
	if req.ReasonCode != nil {
		if *req.ReasonCode < 0 || *req.ReasonCode > 255 {
			writeJSONError(c, "reason_code范围必须在0到255之间！")
			return
		}
		reasonCode = uint8(*req.ReasonCode)
	}
	deviceFlag := 0
	if req.DeviceFlag != nil {
		deviceFlag = *req.DeviceFlag
	} else if sessionID != 0 {
		// Omitted device_flag on a session_id kick targets that exact session across all flags.
		deviceFlag = -1
	}
	if err := s.requireUserUsecase(); err != nil {
		writeJSONError(c, err.Error())
		return
	}
	writeMutationResult(c, s.users.DeviceQuit(c.Request.Context(), userusecase.DeviceQuitCommand{
		UID:        req.UID,
		DeviceFlag: deviceFlag,
		DeviceID:   deviceID,
		SessionID:  sessionID,
		Reason:     req.Reason,
		ReasonCode: reasonCode,
	}))
}

func (s *Server) handleOnlineStatus(c *gin.Context) {
	var uids []string
	if err := c.ShouldBindJSON(&uids); err != nil {
		writeJSONError(c, "数据格式有误！")
		return
	}
	if len(uids) == 0 {
		c.JSON(http.StatusOK, gin.H{"status": http.StatusOK})
		return
	}
	if err := s.requireUserUsecase(); err != nil {
		writeJSONError(c, err.Error())
		return
	}
	statuses, err := s.users.OnlineStatus(c.Request.Context(), uids)
	if err != nil {
		writeJSONError(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, statuses)
}

func (s *Server) handleSystemUIDsAdd(c *gin.Context) {
	var req systemUIDsRequest
	if !bindSystemUIDsRequest(c, &req) {
		return
	}
	if err := s.requireUserUsecase(); err != nil {
		writeJSONError(c, err.Error())
		return
	}
	writeMutationResult(c, s.users.AddSystemUIDs(c.Request.Context(), req.UIDs))
}

func (s *Server) handleSystemUIDsRemove(c *gin.Context) {
	var req systemUIDsRequest
	if !bindSystemUIDsRequest(c, &req) {
		return
	}
	if err := s.requireUserUsecase(); err != nil {
		writeJSONError(c, err.Error())
		return
	}
	writeMutationResult(c, s.users.RemoveSystemUIDs(c.Request.Context(), req.UIDs))
}

func (s *Server) handleSystemUIDsGet(c *gin.Context) {
	if err := s.requireUserUsecase(); err != nil {
		writeJSONError(c, err.Error())
		return
	}
	uids, err := s.users.ListSystemUIDs(c.Request.Context())
	if err != nil {
		writeJSONError(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, uids)
}

func (s *Server) handleSystemUIDsAddToCache(c *gin.Context) {
	var req systemUIDsRequest
	if !bindSystemUIDsRequest(c, &req) {
		return
	}
	if err := s.requireUserUsecase(); err != nil {
		writeJSONError(c, err.Error())
		return
	}
	writeMutationResult(c, s.users.AddSystemUIDsToCache(req.UIDs))
}

func (s *Server) handleSystemUIDsRemoveFromCache(c *gin.Context) {
	var req systemUIDsRequest
	if !bindSystemUIDsRequest(c, &req) {
		return
	}
	if err := s.requireUserUsecase(); err != nil {
		writeJSONError(c, err.Error())
		return
	}
	writeMutationResult(c, s.users.RemoveSystemUIDsFromCache(req.UIDs))
}

func bindSystemUIDsRequest(c *gin.Context, req *systemUIDsRequest) bool {
	if err := c.ShouldBindJSON(req); err != nil {
		writeJSONError(c, "数据格式有误！")
		return false
	}
	return true
}

func (s *Server) requireUserUsecase() error {
	if s == nil || s.users == nil {
		return errUserUsecaseRequired
	}
	return nil
}

var errUserUsecaseRequired = errors.New("user usecase not configured")
