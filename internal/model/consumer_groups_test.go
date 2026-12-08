package model

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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

var composeTopicLoopPattern = regexp.MustCompile(`for topic in ([^;]+); do`)

func TestComposeFilesMatchAllTopics(t *testing.T) {
	want := slices.Clone(AllTopics())
	slices.Sort(want)

	for _, name := range []string{"compose.yaml", "compose.local.yaml"} {
		path := filepath.Join("..", "..", name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		matches := composeTopicLoopPattern.FindStringSubmatch(string(data))
		if len(matches) != 2 {
			path = filepath.Join("..", "..", "deploy", "compose-init.yaml")
			data, err = os.ReadFile(path)
			if err != nil {
				t.Fatalf("read shared initialization services for %s: %v", name, err)
			}
			matches = composeTopicLoopPattern.FindStringSubmatch(string(data))
		}
		if len(matches) != 2 {
			t.Fatalf("%s: redpanda-init topic loop not found in Compose or shared initialization services", name)
		}
		got := strings.Fields(matches[1])
		seen := make(map[string]bool, len(got))
		for _, topic := range got {
			if seen[topic] {
				t.Fatalf("%s: duplicate topic %q", name, topic)
			}
			seen[topic] = true
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			var missing, extra []string
			wantSet := make(map[string]bool, len(want))
			for _, topic := range want {
				wantSet[topic] = true
				if !seen[topic] {
					missing = append(missing, topic)
				}
			}
			for _, topic := range got {
				if !wantSet[topic] {
					extra = append(extra, topic)
				}
			}
			t.Fatalf("%s redpanda-init topics drift from model.AllTopics(): missing=%v extra=%v", name, missing, extra)
		}
	}
}
