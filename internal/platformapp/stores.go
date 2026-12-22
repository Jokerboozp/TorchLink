package platformapp

import "iot-platform/internal/ports"

// stores are the optional capabilities of the opened repository beyond
// ports.Repository.
type stores struct {
	knowledgeStore    ports.KnowledgeReindexStore
	aiRunStore        ports.AIRunStore
	conversationStore ports.AIConversationStore
	manifestStore     ports.AIWorkflowManifestStore
	signalStore       ports.DeviceSignalStore
	telemetryStats    ports.DeviceTelemetryStats
	aiProviderStore   ports.AIProviderConfigStore
	postgresRaw       ports.RawMessageDatabase
}

// unwrapper is a repository decorator that can return the repository it wraps.
type unwrapper interface{ Unwrap() ports.Repository }

// storesOf finds the capabilities of repo.
func storesOf(repo ports.Repository) stores {
	base := repo
	var telemetry ports.DeviceTelemetryStats
	for {
		if t, ok := base.(ports.DeviceTelemetryStats); ok && telemetry == nil {
			telemetry = t
		}
		u, ok := base.(unwrapper)
		if !ok {
			break
		}
		base = u.Unwrap()
	}
	var s stores
	s.knowledgeStore, _ = base.(ports.KnowledgeReindexStore)
	s.aiRunStore, _ = base.(ports.AIRunStore)
	s.conversationStore, _ = base.(ports.AIConversationStore)
	s.manifestStore, _ = base.(ports.AIWorkflowManifestStore)
	s.signalStore, _ = base.(ports.DeviceSignalStore)
	s.telemetryStats = telemetry
	s.aiProviderStore, _ = base.(ports.AIProviderConfigStore)
	s.postgresRaw, _ = base.(ports.RawMessageDatabase)
	return s
}
