package gateway

import gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"

type Handler = gatewaytypes.Handler
type FrameReleaser = gatewaytypes.FrameReleaser
type FrameReleaseControl = gatewaytypes.FrameReleaseControl
type SynchronousRecvackHandler = gatewaytypes.SynchronousRecvackHandler
type SendBatchItem = gatewaytypes.SendBatchItem
type SendOrderKey = gatewaytypes.SendOrderKey
type SendOrderKeyer = gatewaytypes.SendOrderKeyer
type SendBatchHandler = gatewaytypes.SendBatchHandler
type SessionActivator = gatewaytypes.SessionActivator
type SessionActivationRollbacker = gatewaytypes.SessionActivationRollbacker
type Context = gatewaytypes.Context
type TransportCloser = gatewaytypes.TransportCloser
type Observer = gatewaytypes.Observer
type SessionErrorObserver = gatewaytypes.SessionErrorObserver
type AsyncSendObserver = gatewaytypes.AsyncSendObserver
type AsyncAuthObserver = gatewaytypes.AsyncAuthObserver
type AsyncSendAdmissionObserver = gatewaytypes.AsyncSendAdmissionObserver
type TransportPressureObserver = gatewaytypes.TransportPressureObserver
type TransportWriteObserver = gatewaytypes.TransportWriteObserver
type ConnectionEvent = gatewaytypes.ConnectionEvent
type AuthEvent = gatewaytypes.AuthEvent
type AuthFailureClassifier = gatewaytypes.AuthFailureClassifier
type AuthFailureLogFields = gatewaytypes.AuthFailureLogFields
type FrameEvent = gatewaytypes.FrameEvent
type FrameHandleEvent = gatewaytypes.FrameHandleEvent
type SessionErrorEvent = gatewaytypes.SessionErrorEvent
type AsyncSendQueueEvent = gatewaytypes.AsyncSendQueueEvent
type AsyncAuthQueueEvent = gatewaytypes.AsyncAuthQueueEvent
type AsyncAuthAdmissionEvent = gatewaytypes.AsyncAuthAdmissionEvent
type AsyncAuthWaitEvent = gatewaytypes.AsyncAuthWaitEvent
type AsyncSendAdmissionEvent = gatewaytypes.AsyncSendAdmissionEvent
type TransportPressureEvent = gatewaytypes.TransportPressureEvent
type TransportWriteEvent = gatewaytypes.TransportWriteEvent
type AsyncSendBatchEvent = gatewaytypes.AsyncSendBatchEvent
type AsyncSendDispatchWaitEvent = gatewaytypes.AsyncSendDispatchWaitEvent

// DeferredSendBatchHandler separates preparation and ordered result publication.
type DeferredSendBatchHandler = gatewaytypes.DeferredSendBatchHandler

// SingleDeferredSendHandler avoids []SendBatchItem slice allocations on single-item deferred SENDs.
type SingleDeferredSendHandler = gatewaytypes.SingleDeferredSendHandler
