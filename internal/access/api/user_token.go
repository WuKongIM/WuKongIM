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
		msg, hint := describeLegacyBindError(
			err,
			"invalid request",
			"device_flag: 0=APP, 1=WEB, 2=PC, 99=SYSTEM; device_level: 0=Slave, 1=Master",
		)
		setErrorHint(c, hint)
		c.JSON(http.StatusBadRequest, gin.H{"msg": msg, "status": http.StatusBadRequest})
		return
	}
	if err := s.requireUserUsecase(); err != nil {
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
		writeJSONError(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": http.StatusOK})
}
