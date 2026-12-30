package api

import (
	"net/http"

	"github.com/WuKongIM/WuKongIM/internal/contracts/protocolmeta"
	userusecase "github.com/WuKongIM/WuKongIM/internal/usecase/user"
	"github.com/gin-gonic/gin"
)

type updateTokenRequest struct {
	UID         string `json:"uid"`
	Token       string `json:"token"`
	DeviceFlag  uint8  `json:"device_flag"`
	DeviceLevel uint8  `json:"device_level"`
	DeviceID    string `json:"device_id,omitempty"`
}

func (s *Server) handleUpdateToken(c *gin.Context) {
	var req updateTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		setErrorHint(c, describeJSONBindHint(
			err,
			"device_flag: 0=APP, 1=WEB, 2=PC, 99=SYSTEM; device_level: 0=Slave, 1=Master",
		))
		c.JSON(http.StatusBadRequest, gin.H{"msg": "invalid request", "status": http.StatusBadRequest})
		return
	}
	if err := s.requireUserUsecase(); err != nil {
		setErrorHint(c, "user usecase is not configured on this HTTP server")
		writeJSONError(c, err.Error())
		return
	}
	err := s.users.UpdateToken(c.Request.Context(), userusecase.UpdateTokenCommand{
		UID:         req.UID,
		Token:       req.Token,
		DeviceFlag:  protocolmeta.DeviceFlag(req.DeviceFlag),
		DeviceLevel: protocolmeta.DeviceLevel(req.DeviceLevel),
		DeviceID:    req.DeviceID,
	})
	if err != nil {
		setErrorHint(c, "provide non-empty uid and token, device_flag in {0=APP, 1=WEB, 2=PC, 99=SYSTEM}, device_level in {0=Slave, 1=Master}, and optional device_id <= 128 bytes")
		writeJSONError(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": http.StatusOK})
}
