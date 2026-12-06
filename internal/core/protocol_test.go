package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
)

func TestProtocolAssistantRejectsInvalidGoMapping(t *testing.T) {
	err := parser.ValidateModbusCoilConfig(map[string]any{"fields": []any{map[string]any{"name": "x", "coilAddress": -1}}})
	if err == nil {
		t.Fatal("invalid coil address was accepted")
	}
}

func TestParseAndCompileModbusPointTable(t *testing.T) {
	csv := "标识,名称,功能码,地址,数据类型,倍率,轮询周期\n" +
		"temperature,温度,03,40001,int16,0.1,10\n" +
		"pressure,压力,03,40002,uint16,1,10\n" +
		"smoke,烟感,01,0,bool,1,5\n"
	table, warnings, err := ParseModbusPointTable("points.csv", []byte(csv), 15)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 || len(table.Points) != 3 {
		t.Fatalf("unexpected import result: points=%d warnings=%v", len(table.Points), warnings)
	}
	if table.Points[0].Address != 0 || table.Points[0].FunctionCode != 3 || table.Points[0].Scale != 0.1 {
		t.Fatalf("first point was not normalized: %+v", table.Points[0])
	}
	blocks, err := CompileModbusReadBlocks(table.Points)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 {
		t.Fatalf("want two function/interval blocks, got %+v", blocks)
	}
}

func TestPointTableRejectsAmbiguousAddress(t *testing.T) {
	_, _, err := ParseModbusPointTable("points.csv", []byte("名称,地址,数据类型\n温度,100,int16\n"), 10)
	if err == nil || !strings.Contains(err.Error(), "functionCode is required") {
		t.Fatalf("expected explicit function-code error, got %v", err)
	}
}

type countingProtocolRepo struct {
	*memory.Repository
	bindingReads, releaseReads atomic.Int32
}

func (r *countingProtocolRepo) GetProductProtocolBinding(ctx context.Context, tenant, product string) (model.ProductProtocolBinding, error) {
	r.bindingReads.Add(1)
	return r.Repository.GetProductProtocolBinding(ctx, tenant, product)
}

func (r *countingProtocolRepo) GetProtocolRelease(ctx context.Context, tenant, protocol, version string) (model.ProtocolRelease, error) {
	r.releaseReads.Add(1)
	return r.Repository.GetProtocolRelease(ctx, tenant, protocol, version)
}

// Bindings and releases are read once per window, missing bindings included,
// and a change made through this process is visible at once.
func TestProtocolMetadataIsCachedUntilChanged(t *testing.T) {
	ctx := context.Background()
	repo := &countingProtocolRepo{Repository: memory.NewRepository()}
	e := &Engine{Repo: repo}
	for i := 0; i < 3; i++ {
		if _, err := e.productBinding(ctx, "t1", "p1"); !errors.Is(err, model.ErrNotFound) {
			t.Fatalf("missing binding: %v", err)
		}
	}
	if repo.bindingReads.Load() != 1 {
		t.Fatalf("missing binding read %d times, want once", repo.bindingReads.Load())
	}
	if err := repo.CreateProtocolRelease(ctx, model.ProtocolRelease{TenantID: "t1", ProtocolID: "proto", Version: "1", Status: "PUBLISHED"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveProductProtocolBinding(ctx, model.ProductProtocolBinding{TenantID: "t1", ProductID: "p1", ProtocolID: "proto", Version: "1"}); err != nil {
		t.Fatal(err)
	}
	e.ProtocolsChanged("t1")
	binding, err := e.productBinding(ctx, "t1", "p1")
	if err != nil || binding.Version != "1" {
		t.Fatalf("binding change not visible after ProtocolsChanged: %#v %v", binding, err)
	}
	for i := 0; i < 3; i++ {
		if _, err = e.protocolRelease(ctx, "t1", "proto", "1"); err != nil {
			t.Fatal(err)
		}
	}
	if repo.releaseReads.Load() != 1 {
		t.Fatalf("release read %d times, want once", repo.releaseReads.Load())
	}
	if err = repo.UpdateProtocolReleaseStatus(ctx, "t1", "proto", "1", "REVOKED", 0); err != nil {
		t.Fatal(err)
	}
	e.ProtocolsChanged("t1")
	if release, _ := e.protocolRelease(ctx, "t1", "proto", "1"); release.Status != "REVOKED" {
		t.Fatalf("revocation not visible after ProtocolsChanged: %s", release.Status)
	}
}

func TestLookupCacheInvalidationDuringLoad(t *testing.T) {
	var cache lookupCache[string]
	ctx := context.Background()
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_, _ = cache.get(ctx, "tenant-a", "product", time.Minute, false, func(context.Context) (string, error) {
			close(started)
			<-release
			return "old", nil
		})
	}()
	<-started
	// A waiting caller may leave without canceling the owner's lookup.
	waiting, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	_, err := cache.get(waiting, "tenant-a", "product", time.Minute, false, func(context.Context) (string, error) {
		t.Error("duplicate in-flight lookup")
		return "duplicate", nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiter error=%v", err)
	}
	cache.invalidate("tenant-a")
	get := func(value string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return value, nil }
	}
	value, err := cache.get(ctx, "tenant-a", "product", time.Minute, false, get("new"))
	if err != nil || value != "new" {
		t.Fatalf("fresh load=%q err=%v", value, err)
	}
	close(release)
	<-done
	value, err = cache.get(ctx, "tenant-a", "product", time.Minute, false, get("unexpected reload"))
	if err != nil || value != "new" {
		t.Fatalf("old in-flight load repopulated cache: %q %v", value, err)
	}
	_, _ = cache.get(ctx, "tenant-b", "product", time.Minute, false, get("other tenant"))
	cache.invalidate("tenant-a")
	value, _ = cache.get(ctx, "tenant-b", "product", time.Minute, false, get("unexpected reload"))
	if value != "other tenant" {
		t.Fatal("invalidation crossed tenant boundary")
	}
}

func TestLookupCacheExpirationCapacityAndErrors(t *testing.T) {
	var cache lookupCache[int]
	ctx := context.Background()
	calls := 0
	load := func(context.Context) (int, error) { calls++; return calls, nil }
	first, _ := cache.get(ctx, "t", "a", time.Minute, false, load)
	second, _ := cache.get(ctx, "t", "a", time.Minute, false, load)
	if first != second || calls != 1 {
		t.Fatal("cache did not reuse value")
	}
	cache.entries[lookupKey{"t", "a"}].expires = time.Now().Add(-time.Second)
	cache.sweepAt = time.Time{}
	_, _ = cache.get(ctx, "t", "b", time.Minute, false, load)
	if _, found := cache.entries[lookupKey{"t", "a"}]; found {
		t.Fatal("expired entry retained after sweep")
	}
	for i := 0; i < maxLookupCacheEntries+10; i++ {
		_, _ = cache.get(ctx, "t", fmt.Sprint(i), time.Minute, false, load)
	}
	if len(cache.entries) > maxLookupCacheEntries {
		t.Fatal("cache grew beyond bound")
	}
	for _, cacheMissing := range []bool{false, true} {
		cache.invalidate("t")
		calls = 0
		missing := func(context.Context) (int, error) { calls++; return 0, model.ErrNotFound }
		for i := 0; i < 2; i++ {
			_, err := cache.get(ctx, "t", "missing", time.Minute, cacheMissing, missing)
			if !errors.Is(err, model.ErrNotFound) {
				t.Fatal(err)
			}
		}
		want := 2
		if cacheMissing {
			want = 1
		}
		if calls != want {
			t.Fatalf("missing cached=%v calls=%d want=%d", cacheMissing, calls, want)
		}
	}
	calls = 0
	for i := 0; i < 2; i++ {
		_, _ = cache.get(ctx, "t", "unavailable", time.Minute, true, func(context.Context) (int, error) { calls++; return 0, errors.New("unavailable") })
	}
	if calls != 2 {
		t.Fatal("transient failure was cached")
	}
}
