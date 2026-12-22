package model

import (
	"testing"
)

func TestConsumerGroupInventorySingleSourceOfTruth(t *testing.T) {
	if len(ConsumerGroups) != len(ConsumerGroupSpecs) {
		t.Fatalf("ConsumerGroups len=%d, want %d", len(ConsumerGroups), len(ConsumerGroupSpecs))
	}
	if len(DeadLetterGroups) != len(ConsumerGroupSpecs) {
		t.Fatalf("DeadLetterGroups len=%d, want %d", len(DeadLetterGroups), len(ConsumerGroupSpecs))
	}
	allTopics := AllTopics()
	topicSet := make(map[string]bool, len(allTopics))
	for _, topic := range allTopics {
		if topicSet[topic] {
			t.Fatalf("duplicate topic in AllTopics: %q", topic)
		}
		topicSet[topic] = true
	}

	seenGroups := make(map[string]bool, len(ConsumerGroupSpecs))
	for i, spec := range ConsumerGroupSpecs {
		if spec.Group == "" || spec.SourceTopic == "" {
			t.Fatalf("empty consumer group spec at %d: %+v", i, spec)
		}
		if seenGroups[spec.Group] {
			t.Fatalf("duplicate consumer group %q", spec.Group)
		}
		seenGroups[spec.Group] = true
		if ConsumerGroups[i] != spec.Group {
			t.Fatalf("ConsumerGroups[%d]=%q, want %q", i, ConsumerGroups[i], spec.Group)
		}
		if got := DeadLetterGroups[spec.Group]; got != spec.SourceTopic {
			t.Fatalf("DeadLetterGroups[%q]=%q, want %q", spec.Group, got, spec.SourceTopic)
		}
		if !topicSet[spec.SourceTopic] {
			t.Fatalf("source topic %q for group %q missing from AllTopics", spec.SourceTopic, spec.Group)
		}
		if !topicSet[spec.DLQTopic()] {
			t.Fatalf("DLQ topic %q for group %q missing from AllTopics", spec.DLQTopic(), spec.Group)
		}
	}

	wantSpecs := map[string]string{
		GroupParser:                     TopicRaw,
		GroupProcessor:                  TopicDeviceBusiness,
		GroupExternalDispatch:           TopicDeviceBusiness,
		GroupState:                      TopicDeviceState,
		GroupDeviceAlarmNotifications:   TopicAlarmReported,
		GroupAlarmNotifications:         TopicAlarmReported,
		GroupAlarmRecoveryNotifications: TopicAlarmRecovered,
	}
	for group, sourceTopic := range wantSpecs {
		if DeadLetterGroups[group] != sourceTopic {
			t.Fatalf("expected group %q -> %q, got %q", group, sourceTopic, DeadLetterGroups[group])
		}
		if !topicSet[DLQTopic(group)] {
			t.Fatalf("expected DLQ topic %q in AllTopics", DLQTopic(group))
		}
	}
}
