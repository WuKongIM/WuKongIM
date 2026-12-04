package manager

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	managementusecase "github.com/WuKongIM/WuKongIM/internal/usecase/management"
	userusecase "github.com/WuKongIM/WuKongIM/internal/usecase/user"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/gin-gonic/gin"
)

const (
	defaultUsersLimit = 50
	maxUsersLimit     = 200
)

// UsersListResponse is the manager user page response body.
type UsersListResponse struct {
	// Items contains the ordered page items.
	Items []UserListItemDTO `json:"items"`
	// HasMore reports whether another page exists.
	HasMore bool `json:"has_more"`
	// NextCursor is the opaque cursor for the next page when HasMore is true.
	NextCursor string `json:"next_cursor,omitempty"`
}

// UserListItemDTO is the manager-facing user list response item.
type UserListItemDTO struct {
	// UID is the user identifier.
	UID string `json:"uid"`
	// SlotID is the owning physical slot identifier.
	SlotID uint32 `json:"slot_id"`
	// HashSlot is the logical hash slot derived from the UID.
	HashSlot uint16 `json:"hash_slot"`
	// Online reports whether at least one online route exists.
	Online bool `json:"online"`
	// OnlineDeviceCount counts distinct online device flags.
	OnlineDeviceCount int `json:"online_device_count"`
	// OnlineDeviceFlags lists stable manager-facing online device flags.
	OnlineDeviceFlags []string `json:"online_device_flags"`
	// DeviceCount counts stored device token rows.
	DeviceCount int `json:"device_count"`
	// TokenSetCount counts stored device token rows with non-empty tokens.
	TokenSetCount int `json:"token_set_count"`
}

// UserDetailDTO is the manager-facing user detail response body.
type UserDetailDTO struct {
	// UID is the user identifier.
	UID string `json:"uid"`
	// SlotID is the owning physical slot identifier.
	SlotID uint32 `json:"slot_id"`
	// HashSlot is the logical hash slot derived from the UID.
	HashSlot uint16 `json:"hash_slot"`
	// Online reports whether at least one online route exists.
	Online bool `json:"online"`
	// Devices lists stored and online device summaries.
	Devices []UserDeviceDTO `json:"devices"`
	// Connections lists currently known online routes.
	Connections []ConnectionDTO `json:"connections"`
}

// UserDeviceDTO is the manager-facing stored-device summary response body.
type UserDeviceDTO struct {
	// DeviceFlag is the stable manager-facing device flag.
	DeviceFlag string `json:"device_flag"`
	// DeviceLevel is the stable manager-facing device level.
	DeviceLevel string `json:"device_level"`
	// TokenSet reports whether the stored token is non-empty.
	TokenSet bool `json:"token_set"`
	// Online reports whether at least one route exists for this device flag.
	Online bool `json:"online"`
	// OnlineSessionCount counts online sessions for this device flag.
	OnlineSessionCount int `json:"online_session_count"`
}

// ConnectionDTO is one manager-facing user connection row.
type ConnectionDTO struct {
	NodeID      uint64    `json:"node_id"`
	SessionID   uint64    `json:"session_id"`
	UID         string    `json:"uid"`
	DeviceID    string    `json:"device_id"`
	DeviceFlag  string    `json:"device_flag"`
	DeviceLevel string    `json:"device_level"`
	SlotID      uint64    `json:"slot_id"`
	State       string    `json:"state"`
	Listener    string    `json:"listener"`
	ConnectedAt time.Time `json:"connected_at"`
	RemoteAddr  string    `json:"remote_addr"`
	LocalAddr   string    `json:"local_addr"`
}

// KickUserResponseDTO is the manager force-offline response body.
type KickUserResponseDTO struct {
	UID        string `json:"uid"`
	DeviceFlag string `json:"device_flag"`
	Changed    bool   `json:"changed"`
}

// ResetUserTokenResponseDTO is the manager token reset response body.
type ResetUserTokenResponseDTO struct {
	UID         string `json:"uid"`
	DeviceFlag  string `json:"device_flag"`
	DeviceLevel string `json:"device_level"`
	Token       string `json:"token"`
}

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

type kickUserRequestBody struct {
	DeviceFlag string         `json:"device_flag"`
	DeviceID   string         `json:"device_id,omitempty"`
	SessionID  flexibleUint64 `json:"session_id,omitempty"`
	Reason     string         `json:"reason,omitempty"`
	ReasonCode *int           `json:"reason_code,omitempty"`
}

type resetUserTokenRequestBody struct {
	DeviceFlag  string `json:"device_flag"`
	DeviceLevel string `json:"device_level"`
	Token       string `json:"token"`
}

func (s *Server) handleUsers(c *gin.Context) {
	if s.management == nil {
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "management not configured")
		return
	}
	limit, err := parseUsersLimit(c.Query("limit"))
	if err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid limit")
		return
	}
	cursor, err := decodeUserListCursor(c.Query("cursor"))
	if err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid cursor")
		return
	}
	page, err := s.management.ListUsers(c.Request.Context(), managementusecase.ListUsersRequest{
		Limit:   limit,
		Cursor:  cursor,
		Keyword: strings.TrimSpace(c.Query("keyword")),
	})
	if err != nil {
		writeUserError(c, err, "invalid cursor", "users not found")
		return
	}
	nextCursor, err := encodeUserListCursor(page.NextCursor)
	if err != nil {
		jsonError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, UsersListResponse{
		Items:      userListItemDTOs(page.Items),
		HasMore:    page.HasMore,
		NextCursor: nextCursor,
	})
}

func (s *Server) handleUser(c *gin.Context) {
	if s.management == nil {
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "management not configured")
		return
	}
	item, err := s.management.GetUser(c.Request.Context(), c.Param("uid"))
	if err != nil {
		writeUserError(c, err, "invalid uid", "user not found")
		return
	}
	c.JSON(http.StatusOK, userDetailDTO(item))
}

func (s *Server) handleUserKick(c *gin.Context) {
	if s.management == nil {
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "management not configured")
		return
	}
	var body kickUserRequestBody
	if err := bindOptionalJSON(c, &body); err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid json")
		return
	}
	if len(body.Reason) > userusecase.MaxKickReasonBytes {
		jsonError(c, http.StatusBadRequest, "bad_request", "reason too long")
		return
	}
	if body.DeviceID != "" && strings.TrimSpace(body.DeviceID) == "" {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid device_id")
		return
	}
	deviceID := strings.TrimSpace(body.DeviceID)
	if len(deviceID) > userusecase.MaxDeviceIDBytes {
		jsonError(c, http.StatusBadRequest, "bad_request", "device_id too long")
		return
	}
	sessionID := uint64(body.SessionID)
	if deviceID != "" && sessionID != 0 {
		jsonError(c, http.StatusBadRequest, "bad_request", "device_id and session_id cannot both be set")
		return
	}
	var reasonCode uint8
	if body.ReasonCode != nil {
		if *body.ReasonCode < 0 || *body.ReasonCode > 255 {
			jsonError(c, http.StatusBadRequest, "bad_request", "invalid reason_code")
			return
		}
		reasonCode = uint8(*body.ReasonCode)
	}
	resp, err := s.management.KickUser(c.Request.Context(), managementusecase.KickUserRequest{
		UID:        c.Param("uid"),
		DeviceFlag: body.DeviceFlag,
		DeviceID:   deviceID,
		SessionID:  sessionID,
		Reason:     body.Reason,
		ReasonCode: reasonCode,
	})
	if err != nil {
		writeUserError(c, err, "invalid kick request", "user not found")
		return
	}
	c.JSON(http.StatusOK, kickUserResponseDTO(resp))
}

func (s *Server) handleUserTokenReset(c *gin.Context) {
	if s.management == nil {
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "management not configured")
		return
	}
	var body resetUserTokenRequestBody
	if err := bindOptionalJSON(c, &body); err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid json")
		return
	}
	resp, err := s.management.ResetUserToken(c.Request.Context(), managementusecase.ResetUserTokenRequest{
		UID:         c.Param("uid"),
		DeviceFlag:  body.DeviceFlag,
		DeviceLevel: body.DeviceLevel,
		Token:       body.Token,
	})
	if err != nil {
		writeUserError(c, err, "invalid device token reset request", "user not found")
		return
	}
	c.JSON(http.StatusOK, resetUserTokenResponseDTO(resp))
}

func parseUsersLimit(raw string) (int, error) {
	if raw == "" {
		return defaultUsersLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > maxUsersLimit {
		return 0, strconv.ErrSyntax
	}
	return limit, nil
}

func writeUserError(c *gin.Context, err error, badRequestMessage, notFoundMessage string) {
	switch {
	case errors.Is(err, metadb.ErrInvalidArgument):
		jsonError(c, http.StatusBadRequest, "bad_request", badRequestMessage)
	case errors.Is(err, metadb.ErrNotFound):
		jsonError(c, http.StatusNotFound, "not_found", notFoundMessage)
	case controlSnapshotUnavailable(err):
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "controller snapshot unavailable")
	default:
		jsonError(c, http.StatusInternalServerError, "internal_error", err.Error())
	}
}

func userListItemDTOs(items []managementusecase.UserListItem) []UserListItemDTO {
	out := make([]UserListItemDTO, 0, len(items))
	for _, item := range items {
		out = append(out, userListItemDTO(item))
	}
	return out
}

func userListItemDTO(item managementusecase.UserListItem) UserListItemDTO {
	return UserListItemDTO{
		UID:               item.UID,
		SlotID:            item.SlotID,
		HashSlot:          item.HashSlot,
		Online:            item.Online,
		OnlineDeviceCount: item.OnlineDeviceCount,
		OnlineDeviceFlags: append([]string(nil), item.OnlineDeviceFlags...),
		DeviceCount:       item.DeviceCount,
		TokenSetCount:     item.TokenSetCount,
	}
}

func userDetailDTO(item managementusecase.UserDetail) UserDetailDTO {
	return UserDetailDTO{
		UID:         item.UID,
		SlotID:      item.SlotID,
		HashSlot:    item.HashSlot,
		Online:      item.Online,
		Devices:     userDeviceDTOs(item.Devices),
		Connections: connectionDTOs(item.Connections),
	}
}

func userDeviceDTOs(items []managementusecase.UserDevice) []UserDeviceDTO {
	out := make([]UserDeviceDTO, 0, len(items))
	for _, item := range items {
		out = append(out, UserDeviceDTO{
			DeviceFlag:         item.DeviceFlag,
			DeviceLevel:        item.DeviceLevel,
			TokenSet:           item.TokenSet,
			Online:             item.Online,
			OnlineSessionCount: item.OnlineSessionCount,
		})
	}
	return out
}

func connectionDTOs(items []managementusecase.Connection) []ConnectionDTO {
	out := make([]ConnectionDTO, 0, len(items))
	for _, item := range items {
		out = append(out, ConnectionDTO{
			NodeID:      item.NodeID,
			SessionID:   item.SessionID,
			UID:         item.UID,
			DeviceID:    item.DeviceID,
			DeviceFlag:  item.DeviceFlag,
			DeviceLevel: item.DeviceLevel,
			SlotID:      item.SlotID,
			State:       item.State,
			Listener:    item.Listener,
			ConnectedAt: item.ConnectedAt,
			RemoteAddr:  item.RemoteAddr,
			LocalAddr:   item.LocalAddr,
		})
	}
	return out
}

func kickUserResponseDTO(resp managementusecase.KickUserResponse) KickUserResponseDTO {
	return KickUserResponseDTO{UID: resp.UID, DeviceFlag: resp.DeviceFlag, Changed: resp.Changed}
}

func resetUserTokenResponseDTO(resp managementusecase.ResetUserTokenResponse) ResetUserTokenResponseDTO {
	return ResetUserTokenResponseDTO{UID: resp.UID, DeviceFlag: resp.DeviceFlag, DeviceLevel: resp.DeviceLevel, Token: resp.Token}
}

func bindOptionalJSON(c *gin.Context, dst any) error {
	if c.Request == nil || c.Request.Body == nil {
		return nil
	}
	if err := c.ShouldBindJSON(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	return nil
}
