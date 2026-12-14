package demoui

import "embed"

// embeddedHomeDist contains the read-only catalog for all fifteen Demo scenarios.
//
//go:embed all:homedist
var embeddedHomeDist embed.FS

// embeddedDist contains the production Demo bundle compiled by Vite.
//
//go:embed all:dist
var embeddedDist embed.FS

// embeddedStreamDist contains the independent EasySDK stream Demo bundle.
//
//go:embed all:streamdist
var embeddedStreamDist embed.FS

// embeddedSupportDist contains the read-only customer support Demo interface.
//
//go:embed all:supportdist
var embeddedSupportDist embed.FS

// embeddedAgentDist contains the read-only tool-calling Agent Demo interface.
//
//go:embed all:agentdist
var embeddedAgentDist embed.FS

// embeddedMQTTDist contains the smart-store UI; MQTT clients run in the browser.
//
//go:embed all:mqttdist
var embeddedMQTTDist embed.FS

// embeddedLiveDist contains the live-room UI; audience clients run in the browser.
//
//go:embed all:livedist
var embeddedLiveDist embed.FS

// embeddedSwarmDist contains the Multi-Agent Swarm UI backed by its Demo process.
//
//go:embed all:swarmdist
var embeddedSwarmDist embed.FS

// embeddedMultiDeviceDist contains the Multi-Device Sync & Kick UI backed by its Demo process.
//
//go:embed all:multidevicedist
var embeddedMultiDeviceDist embed.FS

// embeddedWebhookDist contains the Webhook Moderation & Push UI backed by its Demo process.
//
//go:embed all:webhookdist
var embeddedWebhookDist embed.FS

// embeddedCollabDist contains the Team Collab & Message Evolution UI backed by its Demo process.
//
//go:embed all:collabdist
var embeddedCollabDist embed.FS

// embeddedGroupGuardDist contains the Group Governance & Privacy Floor UI backed by its Demo process.
//
//go:embed all:groupguarddist
var embeddedGroupGuardDist embed.FS

// embeddedCmdDist contains the SyncOnce CMD & Silent Push UI backed by its Demo process.
//
//go:embed all:cmddist
var embeddedCmdDist embed.FS

// embeddedWhiteboardDist contains the Realtime Collaborative Whiteboard UI backed by its Demo process.
//
//go:embed all:whiteboarddist
var embeddedWhiteboardDist embed.FS

// embeddedCallDist contains the Audio/Video Call Signaling UI backed by its Demo process.
//
//go:embed all:calldist
var embeddedCallDist embed.FS

// embeddedTraceDist contains the Message Trace X-Ray UI backed by its Demo process.
//
//go:embed all:tracedist
var embeddedTraceDist embed.FS
