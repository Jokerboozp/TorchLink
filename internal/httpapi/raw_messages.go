package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"iot-platform/internal/devicescope"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/core"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

func (s *Server) listRaw(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	q := r.URL.Query()
	pagination := parseListPagination(r)
	filter, filterErr := parseRawFilter(q)
	if filterErr != nil {
		problem(w, http.StatusUnprocessableEntity, filterErr.Error())
		return
	}
	filter.TenantID, filter.Limit, filter.Offset = c.TenantID, pagination.PageSize, pagination.Offset
	if after := strings.TrimSpace(q.Get("after")); after != "" {
		cursor, ok := parseRawCursor(after)
		if !ok {
			problem(w, http.StatusBadRequest, "after 须为上一页返回的 nextCursor")
			return
		}
		filter.After = &cursor
	}
	extra := map[string]any{}
	// An unfiltered listing reads only the recent partitions; device, message
	// and time filters keep their full range.
	if filter.Start == 0 && filter.End == 0 && filter.MessageID == "" && filter.DeviceID == "" {
		filter.Start = time.Now().Add(-rawDefaultWindow).UnixMilli()
		extra["window"] = map[string]any{"start": filter.Start, "defaulted": true}
	}
	// Counting stops past rawCountCap; the page shows "10000+".
	filter.CountLimit = rawCountCap + 1
	var (
		items             []model.RawArchiveIndex
		total             int
		listErr, countErr error
		wg                sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		items, listErr = s.engine.Repo.ListRawIndexes(r.Context(), filter)
	}()
	go func() {
		defer wg.Done()
		total, countErr = s.engine.Repo.CountRawIndexes(r.Context(), filter)
	}()
	wg.Wait()
	if listErr != nil {
		s.fail(w, r, listErr, "")
		return
	}
	if countErr != nil {
		s.fail(w, r, countErr, "")
		return
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.MessageID)
	}
	messages, err := s.engine.Repo.GetStandardMessagesByRawIDs(r.Context(), c.TenantID, ids)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	for i := range items {
		if message, ok := messages[items[i].MessageID]; ok {
			items[i].Parsed = true
			items[i].ParsedMessageType = string(message.MessageType)
			items[i].Parser = message.Parser
		}
	}
	extra["totalCapped"] = total > rawCountCap
	// A full page hands out the cursor of the page that follows it.
	if len(items) == pagination.PageSize && len(items) > 0 {
		last := items[len(items)-1]
		extra["nextCursor"] = strconv.FormatInt(last.ReceivedAt, 10) + ":" + last.MessageID
	}
	writeList(w, 200, items, total, pagination, extra)
}

// parseRawCursor reads "<receivedAt>:<messageId>" as returned in nextCursor.
func parseRawCursor(text string) (ports.RawCursor, bool) {
	at, id, ok := strings.Cut(text, ":")
	receivedAt, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil || receivedAt < 0 || id == "" || len(id) > 256 {
		return ports.RawCursor{}, false
	}
	return ports.RawCursor{ReceivedAt: receivedAt, MessageID: id}, true
}

const (
	rawCountCap      = 10000
	rawDefaultWindow = 7 * 24 * time.Hour
)

func (s *Server) rawDetail(w http.ResponseWriter, r *http.Request) {
	idx, err := s.engine.Repo.GetRawIndex(r.Context(), claims(r).TenantID, r.PathValue("id"))
	if err != nil {
		problem(w, 404, "raw message not found")
		return
	}
	raw, err := s.engine.GetRaw(r.Context(), idx)
	if err != nil {
		s.fail(w, r, err, "raw archive could not be read")
		return
	}
	result := map[string]any{"archive": idx, "message": raw, "parseStatus": "UNPARSED", "parseError": idx.ParseError}
	if idx.ParseError != "" {
		result["parseStatus"] = "FAILED"
	}
	if standard, parseErr := s.engine.Repo.GetStandardMessageByRaw(r.Context(), claims(r).TenantID, idx.MessageID); parseErr == nil {
		result["parseStatus"] = "PARSED"
		result["standardMessage"] = standard
	}
	write(w, 200, result)
}

func (s *Server) downloadRaw(w http.ResponseWriter, r *http.Request) {
	idx, err := s.engine.Repo.GetRawIndex(r.Context(), claims(r).TenantID, r.PathValue("id"))
	if err != nil {
		problem(w, 404, "raw message not found")
		return
	}
	raw, err := s.engine.GetRaw(r.Context(), idx)
	if err != nil {
		s.fail(w, r, err, "raw archive could not be read")
		return
	}
	body, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	filename := safeAttachmentName(idx.MessageID) + ".json"
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("X-Content-SHA256", idx.PayloadHash)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(body, '\n'))
	s.audit(r, "raw.download", "raw-message", idx.MessageID, map[string]any{"payloadHash": idx.PayloadHash})
}

func (s *Server) downloadRawBatch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		MessageIDs []string `json:"messageIds"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	if len(in.MessageIDs) == 0 {
		problem(w, http.StatusUnprocessableEntity, "at least one messageId is required")
		return
	}
	if len(in.MessageIDs) > 500 {
		problem(w, 422, "no more than 500 raw messages may be downloaded at once")
		return
	}
	ids := dedupTrimmedIDs(in.MessageIDs)
	if len(ids) == 0 {
		problem(w, http.StatusUnprocessableEntity, "at least one valid messageId is required")
		return
	}
	type archivedRaw struct {
		Index   model.RawArchiveIndex
		Message model.RawMessage
	}
	type fetchResult struct {
		item     archivedRaw
		notFound bool
		err      error
	}
	fetched := make([]fetchResult, len(ids))
	tenantID := claims(r).TenantID
	ctx := r.Context()
	// Bound concurrency to 8 so batch zip exports avoid 500x2 serial round-trips
	// while keeping DB pool and archive I/O pressure bounded.
	sem := make(chan struct{}, min(8, len(ids)))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func(pos int, msgID string) {
			defer wg.Done()
			defer func() { <-sem }()
			idx, err := s.engine.Repo.GetRawIndex(ctx, tenantID, msgID)
			if err != nil {
				fetched[pos] = fetchResult{notFound: true, err: err}
				return
			}
			fetched[pos] = fetchResult{item: archivedRaw{Index: idx}}
		}(i, id)
	}
	wg.Wait()
	totalPayloadSize := 0
	for i, id := range ids {
		if fetched[i].notFound {
			problem(w, 404, "raw message not found: "+id)
			return
		}
		totalPayloadSize += fetched[i].item.Index.PayloadSize
		if totalPayloadSize > 100*1024*1024 {
			problem(w, 413, "selected raw messages exceed the 100 MiB batch limit")
			return
		}
	}
	for i := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func(pos int) {
			defer wg.Done()
			defer func() { <-sem }()
			raw, err := s.engine.GetRaw(ctx, fetched[pos].item.Index)
			if err != nil {
				fetched[pos].err = err
				return
			}
			fetched[pos].item.Message = raw
		}(i)
	}
	wg.Wait()
	items := make([]archivedRaw, len(ids))
	for i, id := range ids {
		if fetched[i].err != nil {
			s.fail(w, r, fetched[i].err, "raw archive could not be read: "+id)
			return
		}
		items[i] = fetched[i].item
	}
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	manifest := make([]model.RawArchiveIndex, 0, len(items))
	for i, item := range items {
		body, err := json.MarshalIndent(item.Message, "", "  ")
		if err != nil {
			s.fail(w, r, err, "")
			return
		}
		name := fmt.Sprintf("报文/%03d_%s.json", i+1, safeAttachmentName(item.Index.MessageID))
		file, err := zw.Create(name)
		if err != nil {
			s.fail(w, r, err, "")
			return
		}
		if _, err = file.Write(append(body, '\n')); err != nil {
			s.fail(w, r, err, "")
			return
		}
		manifest = append(manifest, item.Index)
	}
	manifestBody, _ := json.MarshalIndent(map[string]any{"exportedAt": time.Now().UnixMilli(), "count": len(items), "items": manifest}, "", "  ")
	manifestFile, err := zw.Create("清单.json")
	if err == nil {
		_, err = manifestFile.Write(append(manifestBody, '\n'))
	}
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	if err = zw.Close(); err != nil {
		s.fail(w, r, err, "")
		return
	}
	filename := fmt.Sprintf("原始报文_%s_%d条.zip", time.Now().Format("20060102_150405"), len(items))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="raw-messages.zip"; filename*=UTF-8''%s`, url.QueryEscape(filename)))
	w.Header().Set("X-Archive-Count", strconv.Itoa(len(items)))
	w.Header().Set("Content-Length", strconv.Itoa(archive.Len()))
	w.WriteHeader(http.StatusOK)
	_, _ = archive.WriteTo(w)
	s.audit(r, "raw.download.batch", "raw-message", "batch", map[string]any{"count": len(items), "payloadBytes": totalPayloadSize})
}

func safeAttachmentName(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, value)
}

func (s *Server) startReplay(w http.ResponseWriter, r *http.Request) {
	var v model.ReplayRequest
	if decode(w, r, &v) != nil {
		return
	}
	c := claims(r)
	v.TenantID = c.TenantID
	v.CreatedBy = c.Username
	task, err := s.engine.StartReplay(r.Context(), v)
	if errors.Is(err, core.ErrReplayBusy) {
		problem(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	write(w, 202, task)
}

// cancelReplay records cancellation intent in the shared repository so any API
// replica can cancel a replay regardless of which instance started it.
func (s *Server) cancelReplay(w http.ResponseWriter, r *http.Request) {
	if devicescope.Limited(r.Context()) {
		problem(w, 404, "replay not found")
		return
	}
	if err := s.engine.CancelReplay(r.Context(), claims(r).TenantID, r.PathValue("id")); err != nil {
		if errors.Is(err, model.ErrNotFound) {
			problem(w, http.StatusNotFound, "replay not found")
			return
		}
		if errors.Is(err, core.ErrReplayNotRunning) {
			problem(w, http.StatusConflict, err.Error())
			return
		}
		s.fail(w, r, err, "")
		return
	}
	s.audit(r, "replay.cancel", "replay", r.PathValue("id"), nil)
	write(w, http.StatusAccepted, map[string]any{"cancelling": true})
}

func (s *Server) listReplays(w http.ResponseWriter, r *http.Request) {
	if devicescope.Limited(r.Context()) {
		write(w, 200, map[string]any{"items": []model.ReplayRequest{}, "total": 0})
		return
	}
	limit := 30
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		if n, convErr := strconv.Atoi(rawLimit); convErr == nil && n > 0 {
			limit = min(n, 100)
		}
	}
	items, err := s.engine.Repo.ListReplays(r.Context(), claims(r).TenantID, limit)
	if err != nil {
		s.fail(w, r, err, "读取回放记录失败")
		return
	}
	for i := range items {
		items[i] = s.engine.RefreshReplay(r.Context(), items[i])
	}
	write(w, 200, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) getReplay(w http.ResponseWriter, r *http.Request) {
	v, err := s.engine.Repo.GetReplay(r.Context(), r.PathValue("id"))
	if err != nil {
		problem(w, 404, "replay not found")
		return
	}
	// Only full-scope users can start a replay, so a limited user never owns one.
	if v.TenantID != claims(r).TenantID || devicescope.Limited(r.Context()) {
		problem(w, 404, "replay not found")
		return
	}
	write(w, 200, s.engine.RefreshReplay(r.Context(), v))
}

func parseRawFilter(q url.Values) (ports.RawFilter, error) {
	f := ports.RawFilter{}
	for name, target := range map[string]*string{"messageId": &f.MessageID, "deviceId": &f.DeviceID, "productId": &f.ProductID, "protocol": &f.Protocol, "payloadFormat": &f.PayloadFormat, "parseStatus": &f.ParseStatus, "messageType": &f.MessageType, "parser": &f.Parser} {
		*target = strings.TrimSpace(q.Get(name))
		if len([]rune(*target)) > 256 {
			return f, fmt.Errorf("%s 查询条件不能超过 256 个字符", name)
		}
	}
	f.ParseStatus, f.MessageType = strings.ToUpper(f.ParseStatus), strings.ToUpper(f.MessageType)
	switch f.ParseStatus {
	case "", "PARSED", "FAILED", "UNPARSED":
	default:
		return f, fmt.Errorf("解析状态不支持：%s", f.ParseStatus)
	}
	switch model.MessageType(f.MessageType) {
	case "", model.PropertyReport, model.EventReport, model.AlarmReport, model.StateChange, model.CommandReply, model.LogReport:
	default:
		return f, fmt.Errorf("消息类型不支持：%s", f.MessageType)
	}
	for name, target := range map[string]*int64{"start": &f.Start, "end": &f.End} {
		if value := strings.TrimSpace(q.Get(name)); value != "" {
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 {
				return f, fmt.Errorf("%s 必须为非负毫秒时间戳", name)
			}
			*target = n
		}
	}
	if f.Start > 0 && f.End > 0 && f.Start > f.End {
		return f, fmt.Errorf("开始时间不能晚于结束时间")
	}
	return f, nil
}
