package gateway

import (
	"time"

	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
)

type Authenticator = gatewaytypes.Authenticator
type AuthenticatorFunc = gatewaytypes.AuthenticatorFunc
type AuthResult = gatewaytypes.AuthResult

const (
	// SessionValuePeerAddr identifies the physical TCP peer retained for diagnostics.
	SessionValuePeerAddr           = gatewaytypes.SessionValuePeerAddr
	SessionValueConnectFingerprint = gatewaytypes.SessionValueConnectFingerprint
	SessionValueUID                = gatewaytypes.SessionValueUID
	SessionValueDeviceID           = gatewaytypes.SessionValueDeviceID
	SessionValueDeviceFlag         = gatewaytypes.SessionValueDeviceFlag
	SessionValueDeviceLevel        = gatewaytypes.SessionValueDeviceLevel
	SessionValueProtocolVersion    = gatewaytypes.SessionValueProtocolVersion
	SessionValueEncryptionEnabled  = gatewaytypes.SessionValueEncryptionEnabled
	SessionValueAESKey             = gatewaytypes.SessionValueAESKey
	SessionValueAESIV              = gatewaytypes.SessionValueAESIV
	SessionValueCrypto             = gatewaytypes.SessionValueCrypto
)

type WKProtoAuthOptions struct {
	TokenAuthOn       bool
	EncryptionEnabled bool
	DisableEncryption bool
	NodeID            uint64
	Now               func() time.Time

	IsVisitor         func(uid string) bool
	VerifyToken       func(uid string, deviceFlag frame.DeviceFlag, token string) (frame.DeviceLevel, error)
	VerifyDeviceToken func(uid string, deviceFlag frame.DeviceFlag, deviceID string, token string) (frame.DeviceLevel, error)
	IsBanned          func(uid string) (bool, error)
}

func NewWKProtoAuthenticator(opts WKProtoAuthOptions) Authenticator {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	encryptionEnabled := true
	if opts.DisableEncryption {
		encryptionEnabled = false
	}
	if opts.EncryptionEnabled {
		encryptionEnabled = true
	}

	return AuthenticatorFunc(func(ctx *Context, connect *frame.ConnectPacket) (*AuthResult, error) {
		if connect == nil {
			return &AuthResult{
				Connack: &frame.ConnackPacket{ReasonCode: frame.ReasonAuthFail},
			}, nil
		}

		deviceLevel := frame.DeviceLevelSlave
		if opts.TokenAuthOn && !isVisitor(opts.IsVisitor, connect.UID) {
			if connect.Token == "" || (opts.VerifyDeviceToken == nil && opts.VerifyToken == nil) {
				return &AuthResult{
					Connack: &frame.ConnackPacket{ReasonCode: frame.ReasonAuthFail},
				}, nil
			}

			var (
				level frame.DeviceLevel
				err   error
			)
			if opts.VerifyDeviceToken != nil {
				level, err = opts.VerifyDeviceToken(connect.UID, connect.DeviceFlag, connect.DeviceID, connect.Token)
			} else {
				level, err = opts.VerifyToken(connect.UID, connect.DeviceFlag, connect.Token)
			}
			if err != nil {
				return &AuthResult{
					Connack: &frame.ConnackPacket{ReasonCode: frame.ReasonAuthFail},
				}, nil
			}
			deviceLevel = level
		}

		if opts.IsBanned != nil {
			banned, err := opts.IsBanned(connect.UID)
			if err != nil || banned {
				reason := frame.ReasonBan
				if err != nil {
					reason = frame.ReasonAuthFail
				}
				return &AuthResult{
					Connack: &frame.ConnackPacket{ReasonCode: reason},
				}, nil
			}
		}

		serverVersion := connect.Version
		if serverVersion == 0 || serverVersion > frame.LatestVersion {
			serverVersion = frame.LatestVersion
		}

		timeDiff := nowFn().UnixMilli() - connect.ClientTimestamp
		isJSONRPC := ctx != nil && ctx.Protocol == "jsonrpc"
		if isJSONRPC && connect.ClientTimestamp == 0 {
			timeDiff = 0
		}
		connack := &frame.ConnackPacket{
			ReasonCode:    frame.ReasonSuccess,
			TimeDiff:      timeDiff,
			ServerVersion: serverVersion,
			NodeId:        opts.NodeID,
		}
		connack.HasServerVersion = connect.Version > 3

		sessionValues := map[string]any{
			SessionValueUID:             connect.UID,
			SessionValueDeviceID:        connect.DeviceID,
			SessionValueDeviceFlag:      connect.DeviceFlag,
			SessionValueDeviceLevel:     deviceLevel,
			SessionValueProtocolVersion: serverVersion,
		}
		if encryptionEnabled && !isJSONRPC {
			if connect.ClientKey == "" {
				return &AuthResult{
					Connack: &frame.ConnackPacket{ReasonCode: frame.ReasonClientKeyIsEmpty},
				}, nil
			}
			sessionKeys, serverKey, err := wkprotoenc.NegotiateServerSession(connect.ClientKey)
			if err != nil {
				return &AuthResult{
					Connack: &frame.ConnackPacket{ReasonCode: frame.ReasonAuthFail},
				}, nil
			}
			sessionCrypto, err := wkprotoenc.NewSessionCrypto(sessionKeys)
			if err != nil {
				return &AuthResult{
					Connack: &frame.ConnackPacket{ReasonCode: frame.ReasonAuthFail},
				}, nil
			}
			connack.ServerKey = serverKey
			connack.Salt = string(sessionKeys.AESIV)
			sessionValues[SessionValueEncryptionEnabled] = true
			sessionValues[SessionValueAESKey] = sessionKeys.AESKey
			sessionValues[SessionValueAESIV] = sessionKeys.AESIV
			sessionValues[SessionValueCrypto] = sessionCrypto
		}

		return &AuthResult{
			Connack:       connack,
			SessionValues: sessionValues,
		}, nil
	})
}

func isVisitor(fn func(uid string) bool, uid string) bool {
	if fn == nil {
		return false
	}
	return fn(uid)
}
