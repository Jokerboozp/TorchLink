package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"iot-platform/internal/model"
)

func TestTopicPlanNeverShrinksOrReplicatesSilently(t *testing.T) {
	existing := map[string]topicState{
		model.TopicRaw:            {Partitions: 24, Replication: 3},
		model.TopicDeviceBusiness: {Partitions: 12, Replication: 3},
		model.TopicAlarmRaised:    {Partitions: 24, Replication: 1},
	}
	plan := planTopics(existing, model.AllTopics(), 24, 3)
	got := map[string]string{}
	for _, a := range plan {
		got[a.Topic] = a.Action
	}
	if got[model.TopicRaw] != "ok" || got[model.TopicDeviceBusiness] != "too_few_partitions" || got[model.TopicAlarmRaised] != "under_replicated" || got[model.DLQTopic("processor")] != "create" {
		t.Fatal(got)
	}
	if len(plan) != len(model.AllTopics()) {
		t.Fatal("inventory not fully planned")
	}
}

func TestTopicPlanFreshAndUpgradeMissingNewDLQTopics(t *testing.T) {
	newDLQs := []string{
		model.DLQTopic(model.GroupAlarmNotifications),
		model.DLQTopic(model.GroupAlarmRecoveryNotifications),
		model.DLQTopic(model.GroupExternalDispatch),
	}

	// Fresh deployment: every topic in model.AllTopics() must be planned for creation.
	freshPlan := planTopics(map[string]topicState{}, model.AllTopics(), 24, 3)
	if len(freshPlan) != len(model.AllTopics()) {
		t.Fatalf("fresh plan len=%d, want %d", len(freshPlan), len(model.AllTopics()))
	}
	freshActions := make(map[string]string, len(freshPlan))
	for _, a := range freshPlan {
		if a.Action != "create" {
			t.Fatalf("fresh topic %q action=%q, want create", a.Topic, a.Action)
		}
		freshActions[a.Topic] = a.Action
	}
	for _, dlq := range newDLQs {
		if freshActions[dlq] != "create" {
			t.Fatalf("fresh deployment missing DLQ topic %q", dlq)
		}
	}

	// Existing deployment upgraded from an earlier release: only the newly added
	// DLQ topics are missing and planned for creation; existing topics stay ok.
	missingSet := make(map[string]bool, len(newDLQs))
	for _, dlq := range newDLQs {
		missingSet[dlq] = true
	}
	existing := make(map[string]topicState, len(model.AllTopics()))
	for _, topic := range model.AllTopics() {
		if !missingSet[topic] {
			existing[topic] = topicState{Partitions: 24, Replication: 3}
		}
	}
	upgradePlan := planTopics(existing, model.AllTopics(), 24, 3)
	var toCreate []string
	for _, a := range upgradePlan {
		if missingSet[a.Topic] {
			if a.Action != "create" {
				t.Fatalf("missing DLQ topic %q action=%q, want create", a.Topic, a.Action)
			}
			toCreate = append(toCreate, a.Topic)
			continue
		}
		if a.Action != "ok" {
			t.Fatalf("existing topic %q action=%q, want ok", a.Topic, a.Action)
		}
	}
	if len(toCreate) != len(newDLQs) {
		t.Fatalf("upgrade create topics=%v, want %v", toCreate, newDLQs)
	}
}

func TestClickHouseClusterCheckRequiresEveryNodeLayout(t *testing.T) {
	body := `{"host":"ch1","name":"iot_telemetry","engine":"Distributed"}
{"host":"ch1","name":"iot_telemetry_local","engine":"ReplicatedMergeTree"}
{"host":"ch1","name":"iot_raw_message","engine":"Distributed"}
{"host":"ch1","name":"iot_raw_message_local","engine":"ReplicatedMergeTree"}
{"host":"ch2","name":"iot_telemetry","engine":"MergeTree"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()
	c := clickhouseTables(context.Background(), srv.URL, "iot_cluster")
	if c.OK {
		t.Fatal("a node with single-node tables passed", c.Detail)
	}
}
