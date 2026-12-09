package proxy

import "context"

// RegisterRPCHandlerFunc registers one Slot proxy RPC handler.
type RegisterRPCHandlerFunc func(serviceID uint8, handler func(context.Context, []byte) ([]byte, error))

type storeRPCRegistration struct {
	serviceID uint8
	handler   storeRPCHandlerFunc
}

type storeRPCHandlerFunc func(context.Context, []byte) ([]byte, error)

func (f storeRPCHandlerFunc) HandleRPC(ctx context.Context, payload []byte) ([]byte, error) {
	return f(ctx, payload)
}

func registerStoreRPCHandlers(cluster Cluster, store *Store) {
	if cluster == nil || store == nil {
		return
	}
	registerSelectedStoreRPCHandlers(cluster, storeRPCHandlers(store))
}

func registerSelectedStoreRPCHandlers(cluster Cluster, handlers []storeRPCRegistration) {
	if cluster == nil {
		return
	}
	registerPromotedStoreRPCHandlers(cluster, handlers)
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
		{serviceID: sendPermissionRPCServiceID, handler: store.handleSendPermissionRPC},
		{serviceID: channelMigrationRPCServiceID, handler: store.handleChannelMigrationRPC},
		{serviceID: pluginBindingRPCServiceID, handler: store.handlePluginBindingRPC},
		{serviceID: membershipRPCServiceID, handler: store.handleMembershipRPC},
		{serviceID: messageUpdateRPCServiceID, handler: store.handleMessageUpdateReadRPC},
		{serviceID: nodeMessageUpdateRPCServiceID, handler: store.handleNodeMessageUpdateReadRPC},
		{serviceID: nodePermissionBatchRPCServiceID, handler: store.handleNodePermissionBatchRPC},
		{serviceID: nodeRuntimeMetaBatchRPCServiceID, handler: store.handleNodeRuntimeMetaBatchRPC},
		{serviceID: mqttReadRPCServiceID, handler: store.handleMQTTReadRPC},
		{serviceID: agentGroupRPCServiceID, handler: store.handleAgentGroupRPC},
	}
}
