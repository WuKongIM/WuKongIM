package proxy

import (
	"context"

	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

// RegisterRPCHandlerFunc registers one Slot proxy RPC handler.
type RegisterRPCHandlerFunc func(serviceID uint8, handler func(context.Context, []byte) ([]byte, error))

type storeRPCRegistration struct {
	serviceID    uint8
	handler      storeRPCHandlerFunc
	ownedHandler func(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error)
}

type storeRPCHandlerFunc func(context.Context, []byte) ([]byte, error)

func (f storeRPCHandlerFunc) HandleRPC(ctx context.Context, payload []byte) ([]byte, error) {
	return f(ctx, payload)
}

func registerStoreRPCHandlers(cluster Cluster, store *Store) bool {
	if cluster == nil || store == nil {
		return false
	}
	return registerSelectedStoreRPCHandlers(cluster, storeRPCHandlers(store))
}

func registerSelectedStoreRPCHandlers(cluster Cluster, handlers []storeRPCRegistration) bool {
	if cluster == nil {
		return false
	}
	return registerPromotedStoreRPCHandlers(cluster, handlers)
}

// RegisterRPCHandlers exposes Store-owned RPC handlers to composition roots.
func (s *Store) RegisterRPCHandlers(register RegisterRPCHandlerFunc) {
	if s == nil || register == nil {
		return
	}
	for _, handler := range storeRPCHandlers(s) {
		register(handler.serviceID, handler.handler)
	}
}

func storeRPCHandlers(store *Store) []storeRPCRegistration {
	return []storeRPCRegistration{
		{serviceID: runtimeMetaRPCServiceID, handler: store.handleRuntimeMetaRPC},
		{serviceID: identityRPCServiceID, handler: store.handleIdentityRPC},
		{serviceID: subscriberRPCServiceID, handler: store.handleSubscriberRPC},
		{serviceID: channelRPCServiceID, handler: store.handleChannelRPC},
		{serviceID: permissionBatchRPCServiceID, handler: store.handlePermissionBatchRPC},
		{serviceID: sendPermissionBinaryRPCServiceID, handler: store.handleSendPermissionBinaryRPC, ownedHandler: store.handleSendPermissionBinaryRPCOwned},
		{serviceID: sendPermissionRPCServiceID, handler: store.handleSendPermissionRPC, ownedHandler: store.handleSendPermissionRPCOwned},
		{serviceID: channelMigrationRPCServiceID, handler: store.handleChannelMigrationRPC},
		{serviceID: pluginBindingRPCServiceID, handler: store.handlePluginBindingRPC},
		{serviceID: membershipRPCServiceID, handler: store.handleMembershipRPC, ownedHandler: store.handleMembershipRPCOwned},
		{serviceID: messageUpdateRPCServiceID, handler: store.handleMessageUpdateReadRPC},
		{serviceID: nodeMessageUpdateRPCServiceID, handler: store.handleNodeMessageUpdateReadRPC, ownedHandler: store.handleNodeMessageUpdateReadRPCOwned},
		{serviceID: nodePermissionBatchRPCServiceID, handler: store.handleNodePermissionBatchRPC, ownedHandler: store.handleNodePermissionBatchRPCOwned},
		{serviceID: nodeRuntimeMetaBatchRPCServiceID, handler: store.handleNodeRuntimeMetaBatchRPC, ownedHandler: store.handleNodeRuntimeMetaBatchRPCOwned},
		{serviceID: mqttReadRPCServiceID, handler: store.handleMQTTReadRPC},
		{serviceID: agentGroupRPCServiceID, handler: store.handleAgentGroupRPC},
	}
}
