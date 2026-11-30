//go:build e2e

package suite

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	productconfig "github.com/WuKongIM/WuKongIM/internal/config"
	"github.com/pelletier/go-toml/v2"
)

const staticThreeNodeClusterID = "wukongim-e2e-three"

// NodeSpec describes the external runtime inputs for one e2e node process.
type NodeSpec struct {
	ID          uint64
	Name        string
	RootDir     string
	DataDir     string
	ConfigPath  string
	StdoutPath  string
	StderrPath  string
	ClusterAddr string
	GatewayAddr string
	// WebSocketAddr is an optional loopback WKProto-over-WebSocket listener.
	WebSocketAddr string
	// MQTTWebSocketAddr is an optional independent MQTT-over-WebSocket listener.
	MQTTWebSocketAddr string
	APIAddr           string
	ManagerAddr       string
	LogDir            string
	// ConfigOverrides appends or replaces rendered WK_* config keys for one node.
	ConfigOverrides map[string]string
	// ConfigFileOnly prevents mirroring rendered TOML into product environment variables.
	ConfigFileOnly bool
	// Env appends explicit process controls after any generated config environment.
	Env []string
}

// RenderSingleNodeConfig renders a real wukongim.toml file for a single-node cluster.
func RenderSingleNodeConfig(spec NodeSpec) string {
	return RenderClusterConfig(spec, []NodeSpec{spec})
}

// RenderClusterConfig renders one real wukongim.toml file for a static cluster node.
func RenderClusterConfig(local NodeSpec, nodes []NodeSpec) string {
	if len(nodes) == 0 {
		nodes = []NodeSpec{local}
	}
	initialSlotCount := 1
	hashSlotCount := 4
	replicaN := len(nodes)
	if len(nodes) > 1 {
		initialSlotCount = len(nodes)
		hashSlotCount = 16
	}
	lines := []configLine{
		{key: "WK_NODE_ID", value: fmt.Sprintf("%d", local.ID)},
		{key: "WK_NODE_DATA_DIR", value: local.DataDir},
		{key: "WK_CLUSTER_LISTEN_ADDR", value: local.ClusterAddr},
		{key: "WK_CLUSTER_INITIAL_SLOT_COUNT", value: fmt.Sprintf("%d", initialSlotCount)},
		{key: "WK_CLUSTER_HASH_SLOT_COUNT", value: fmt.Sprintf("%d", hashSlotCount)},
		{key: "WK_CLUSTER_SLOT_REPLICA_N", value: fmt.Sprintf("%d", replicaN)},
		{key: "WK_API_LISTEN_ADDR", value: local.APIAddr},
		{key: "WK_METRICS_ENABLE", value: "true"},
		{key: "WK_GATEWAY_LISTENERS", value: renderGatewayListenersWithMQTT(local.GatewayAddr, local.WebSocketAddr, local.MQTTWebSocketAddr)},
		{key: "WK_GATEWAY_SEND_TIMEOUT", value: "5s"},
		{key: "WK_PLUGIN_ENABLE", value: "false"},
	}
	if local.WebSocketAddr != "" {
		lines = append(lines, configLine{key: "WK_EXTERNAL_WSADDR", value: browserWebSocketURL(local.WebSocketAddr)})
	}
	if local.ManagerAddr != "" {
		lines = append(lines, configLine{key: "WK_MANAGER_LISTEN_ADDR", value: local.ManagerAddr})
		lines = append(lines, defaultManagerAuthConfigLines(local.ConfigOverrides)...)
	}
	if len(nodes) > 1 {
		lines = append(lines,
			configLine{key: "WK_CLUSTER_ID", value: staticThreeNodeClusterID},
			configLine{key: "WK_CLUSTER_NODES", value: marshalClusterNodes(nodes)},
		)
	}
	if local.LogDir != "" {
		lines = append(lines, configLine{key: "WK_LOG_DIR", value: local.LogDir})
	}
	lines = applyConfigOverrides(lines, local.ConfigOverrides)

	return renderConfigTOML(lines)
}

// RenderSeedJoinNodeConfig renders a seed-join node config without static cluster nodes.
func RenderSeedJoinNodeConfig(local NodeSpec, cfg SeedJoinNodeConfig) string {
	clusterID := strings.TrimSpace(cfg.ClusterID)
	if clusterID == "" {
		clusterID = staticThreeNodeClusterID
	}
	joinAddr := strings.TrimSpace(cfg.JoinAddr)
	if joinAddr == "" {
		joinAddr = local.ClusterAddr
	}

	lines := []configLine{
		{key: "WK_NODE_ID", value: fmt.Sprintf("%d", local.ID)},
		{key: "WK_NODE_DATA_DIR", value: local.DataDir},
		{key: "WK_CLUSTER_LISTEN_ADDR", value: local.ClusterAddr},
		{key: "WK_CLUSTER_ID", value: clusterID},
		{key: "WK_CLUSTER_SEEDS", value: marshalStringList(cfg.Seeds)},
		{key: "WK_CLUSTER_ADVERTISE_ADDR", value: joinAddr},
		{key: "WK_CLUSTER_JOIN_TOKEN", value: strings.TrimSpace(cfg.JoinToken)},
		{key: "WK_CLUSTER_INITIAL_SLOT_COUNT", value: "3"},
		{key: "WK_CLUSTER_HASH_SLOT_COUNT", value: "16"},
		{key: "WK_CLUSTER_SLOT_REPLICA_N", value: "3"},
		{key: "WK_API_LISTEN_ADDR", value: local.APIAddr},
		{key: "WK_METRICS_ENABLE", value: "true"},
		{key: "WK_GATEWAY_LISTENERS", value: renderGatewayListenersWithMQTT(local.GatewayAddr, local.WebSocketAddr, local.MQTTWebSocketAddr)},
		{key: "WK_GATEWAY_SEND_TIMEOUT", value: "5s"},
		{key: "WK_PLUGIN_ENABLE", value: "false"},
	}
	if local.WebSocketAddr != "" {
		lines = append(lines, configLine{key: "WK_EXTERNAL_WSADDR", value: browserWebSocketURL(local.WebSocketAddr)})
	}
	if local.ManagerAddr != "" {
		lines = append(lines, configLine{key: "WK_MANAGER_LISTEN_ADDR", value: local.ManagerAddr})
		lines = append(lines, defaultManagerAuthConfigLines(local.ConfigOverrides)...)
	}
	if local.LogDir != "" {
		lines = append(lines, configLine{key: "WK_LOG_DIR", value: local.LogDir})
	}
	lines = applyConfigOverrides(lines, local.ConfigOverrides)

	return renderConfigTOML(lines)
}

func renderGatewayListeners(gatewayAddr, webSocketAddr string) string {
	return renderGatewayListenersWithMQTT(gatewayAddr, webSocketAddr, "")
}

func renderGatewayListenersWithMQTT(gatewayAddr, webSocketAddr, mqttWebSocketAddr string) string {
	listeners := []map[string]string{{"name": "tcp-wkproto", "network": "tcp", "address": gatewayAddr, "transport": "gnet", "protocol": "wkproto"}}
	if strings.TrimSpace(webSocketAddr) != "" {
		listeners = append(listeners, map[string]string{"name": "ws-wkproto", "network": "websocket", "address": webSocketAddr, "path": "/ws", "transport": "gnet", "protocol": "wsmux"})
	}
	if strings.TrimSpace(mqttWebSocketAddr) != "" {
		listeners = append(listeners, map[string]string{"name": "mqtt-ws", "network": "websocket", "address": mqttWebSocketAddr, "path": "/mqtt", "transport": "gnet", "protocol": "mqtt"})
	}
	body, _ := json.Marshal(listeners)
	return string(body)
}

func browserWebSocketURL(webSocketAddr string) string {
	webSocketAddr = strings.TrimSpace(webSocketAddr)
	if webSocketAddr == "" {
		return ""
	}
	return "ws://" + webSocketAddr + "/ws"
}

func marshalClusterNodes(nodes []NodeSpec) string {
	type clusterNode struct {
		ID   uint64 `json:"id"`
		Addr string `json:"addr"`
	}

	items := make([]clusterNode, 0, len(nodes))
	for _, node := range nodes {
		items = append(items, clusterNode{ID: node.ID, Addr: node.ClusterAddr})
	}

	data, err := json.Marshal(items)
	if err != nil {
		panic(fmt.Sprintf("marshal cluster nodes: %v", err))
	}
	return string(data)
}

func marshalStringList(items []string) string {
	data, err := json.Marshal(items)
	if err != nil {
		panic(fmt.Sprintf("marshal string list: %v", err))
	}
	return string(data)
}

type configLine struct {
	key   string
	value string
}

func applyConfigOverrides(lines []configLine, overrides map[string]string) []configLine {
	if len(overrides) == 0 {
		return lines
	}

	extraKeys := make([]string, 0, len(overrides))
	for key, value := range overrides {
		replaced := false
		for i := range lines {
			if lines[i].key != key {
				continue
			}
			lines[i].value = value
			replaced = true
			break
		}
		if !replaced {
			extraKeys = append(extraKeys, key)
		}
	}

	sort.Strings(extraKeys)
	for _, key := range extraKeys {
		lines = append(lines, configLine{key: key, value: overrides[key]})
	}
	return lines
}

func envFromConfig(config string) []string {
	if env := envFromLegacyKeyValueConfig(config); len(env) > 0 {
		return env
	}
	env, err := envFromTOMLConfig(config)
	if err != nil {
		panic(err)
	}
	return env
}

func envFromLegacyKeyValueConfig(config string) []string {
	var env []string
	for _, rawLine := range strings.Split(config, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if !strings.HasPrefix(key, "WK_") {
			continue
		}
		env = append(env, key+"="+strings.TrimSpace(value))
	}
	return env
}

func renderConfigTOML(lines []configLine) string {
	type section struct {
		name  string
		lines []configLine
	}
	schema := schemaByEnvKey()
	sections := map[string]*section{}
	var order []string
	for _, line := range lines {
		field, ok := schema[line.key]
		if !ok {
			panic(fmt.Sprintf("unsupported config key %s", line.key))
		}
		sectionName, _ := splitTOMLPath(field.TOMLPath)
		if _, ok := sections[sectionName]; !ok {
			sections[sectionName] = &section{name: sectionName}
			order = append(order, sectionName)
		}
		sections[sectionName].lines = append(sections[sectionName].lines, line)
	}

	var b strings.Builder
	for sectionIndex, sectionName := range order {
		if sectionIndex > 0 {
			b.WriteByte('\n')
		}
		if sectionName != "" {
			fmt.Fprintf(&b, "[%s]\n", sectionName)
		}
		for _, line := range sections[sectionName].lines {
			field := schema[line.key]
			_, key := splitTOMLPath(field.TOMLPath)
			fmt.Fprintf(&b, "%s = %s\n", key, tomlLiteral(field.Kind, line.value))
		}
	}
	return b.String()
}

func schemaByEnvKey() map[string]productconfig.SchemaField {
	fields := productconfig.SchemaFields()
	out := make(map[string]productconfig.SchemaField, len(fields))
	for _, field := range fields {
		out[field.EnvKey] = field
	}
	return out
}

func schemaByTOMLPath() map[string]productconfig.SchemaField {
	fields := productconfig.SchemaFields()
	out := make(map[string]productconfig.SchemaField, len(fields))
	for _, field := range fields {
		out[field.TOMLPath] = field
	}
	return out
}

func splitTOMLPath(path string) (string, string) {
	parts := strings.Split(path, ".")
	if len(parts) == 1 {
		return "", path
	}
	return strings.Join(parts[:len(parts)-1], "."), parts[len(parts)-1]
}

func tomlLiteral(kind string, value string) string {
	switch kind {
	case "string", "duration":
		return strconv.Quote(value)
	case "bool", "int", "uint64", "uint32", "uint16", "float":
		return value
	case "string_list", "object_list":
		var parsed any
		if err := json.Unmarshal([]byte(value), &parsed); err != nil {
			panic(fmt.Sprintf("parse %s list value %q: %v", kind, value, err))
		}
		return tomlInlineValue(parsed)
	default:
		panic(fmt.Sprintf("unsupported config kind %s", kind))
	}
}

func tomlInlineValue(value any) string {
	switch typed := value.(type) {
	case nil:
		panic("TOML does not support null inline values")
	case string:
		return strconv.Quote(typed)
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case []any:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			items = append(items, tomlInlineValue(item))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, key+" = "+tomlInlineValue(typed[key]))
		}
		return "{ " + strings.Join(parts, ", ") + " }"
	default:
		panic(fmt.Sprintf("unsupported inline TOML value %T", value))
	}
}

func envFromTOMLConfig(config string) ([]string, error) {
	var raw map[string]any
	if err := toml.Unmarshal([]byte(config), &raw); err != nil {
		return nil, fmt.Errorf("parse rendered TOML config: %w", err)
	}
	flat := map[string]any{}
	flattenTOMLConfig("", raw, flat)
	known := schemaByTOMLPath()
	env := make([]string, 0, len(flat))
	for _, field := range productconfig.SchemaFields() {
		value, ok := flat[field.TOMLPath]
		if !ok {
			continue
		}
		text, err := envStringFromTOMLValue(field.Kind, value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", field.TOMLPath, err)
		}
		env = append(env, field.EnvKey+"="+text)
		delete(known, field.TOMLPath)
	}
	return env, nil
}

func flattenTOMLConfig(prefix string, value any, out map[string]any) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			next := key
			if prefix != "" {
				next = prefix + "." + key
			}
			flattenTOMLConfig(next, child, out)
		}
	case []any:
		out[prefix] = typed
	default:
		out[prefix] = typed
	}
}

func envStringFromTOMLValue(kind string, value any) (string, error) {
	switch kind {
	case "string", "duration":
		text, ok := value.(string)
		if !ok {
			return "", fmt.Errorf("value must be string")
		}
		return strings.TrimSpace(text), nil
	case "bool":
		v, ok := value.(bool)
		if !ok {
			return "", fmt.Errorf("value must be bool")
		}
		return strconv.FormatBool(v), nil
	case "int", "uint64", "uint32", "uint16":
		switch n := value.(type) {
		case int64:
			return strconv.FormatInt(n, 10), nil
		case int:
			return strconv.Itoa(n), nil
		default:
			return "", fmt.Errorf("value must be integer")
		}
	case "float":
		switch n := value.(type) {
		case float64:
			return strconv.FormatFloat(n, 'f', -1, 64), nil
		case int64:
			return strconv.FormatInt(n, 10), nil
		default:
			return "", fmt.Errorf("value must be number")
		}
	case "string_list", "object_list":
		data, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		return string(data), nil
	default:
		return "", fmt.Errorf("unsupported kind %s", kind)
	}
}
