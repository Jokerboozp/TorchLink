package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"iot-platform/internal/aioutput"
	"iot-platform/internal/ports"
)

const token = "mock-harness-token-at-least-32-characters"

func callMockStream(t *testing.T, baseURL, svcToken string, reqBody map[string]any) (int, ports.AIWorkflowEvent) {
	t.Helper()
	raw, _ := json.Marshal(reqBody)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/chat/stream", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-IOT-Harness-Token", svcToken)
	req.Header.Set("Authorization", "Bearer t")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, ports.AIWorkflowEvent{}
	}
	var last ports.AIWorkflowEvent
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		var ev ports.AIWorkflowEvent
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Type == "run.completed" {
			last = ev
		}
	}
	return resp.StatusCode, last
}

func TestMockSatisfiesPlatformContract(t *testing.T) {
	srv := httptest.NewServer(newServer(token, 50*time.Millisecond, 0, 1, 0))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("health failed: err=%v resp=%v", err, resp)
	}
	resp.Body.Close()

	status, ev := callMockStream(t, srv.URL, token, map[string]any{"runId": "r1", "workflowId": "alarm-handler", "question": "q"})
	if status != http.StatusOK {
		t.Fatalf("alarm-handler status=%d", status)
	}
	analysis, err := aioutput.DecodeAlarmAnalysis(ev.Answer, "a1", "mock")
	if err != nil || len(analysis.PossibleReasons) == 0 || len(analysis.Suggestions) == 0 {
		t.Fatal("alarm analysis answer rejected by the platform decoder", analysis, err)
	}
	if ev.Usage == nil || ev.Usage.InputTokens != 1 || ev.Usage.OutputTokens == 0 {
		t.Fatalf("usage was not reported: %+v", ev)
	}

	status, draft := callMockStream(t, srv.URL, token, map[string]any{"runId": "r2", "workflowId": "rule-drafter", "question": "q"})
	if status != http.StatusOK {
		t.Fatalf("rule-drafter status=%d", status)
	}
	if _, err = aioutput.DecodeRuleDraft(draft.Answer); err != nil {
		t.Fatal("rule draft rejected", err)
	}

	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st, _ := callMockStream(t, srv.URL, token, map[string]any{"runId": "c" + string(rune('0'+i)), "workflowId": "ops-assistant", "question": "q"})
			statuses <- st
		}(i)
	}
	wg.Wait()
	close(statuses)
	busy := 0
	for st := range statuses {
		if st == http.StatusTooManyRequests {
			busy++
		}
	}
	if busy != 1 {
		t.Fatal("concurrency limit not enforced", busy)
	}

	badReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/stream", bytes.NewReader([]byte(`{}`)))
	badReq.Header.Set("X-IOT-Harness-Token", "wrong-token-but-long-enough-0123456789")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode == http.StatusOK {
		t.Fatal("wrong token accepted")
	}
}
