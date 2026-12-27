package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/woodleighschool/onomazo/internal/domain"
	"github.com/woodleighschool/onomazo/internal/planner"
	"github.com/woodleighschool/onomazo/internal/state"
)

func TestReconcilePlanIsReadOnly(t *testing.T) {
	t.Parallel()
	source := &fakeSource{name: "fixture", devices: []domain.Device{{
		ID:           "device-1",
		Namespace:    "devices",
		SerialNumber: "SERIAL-1",
		CurrentName:  "OLD",
		Platform:     "macos",
		UserID:       "unit",
	}}}
	intentLedger := &spyLedger{}
	service := newTestService(t, Options{
		Sources:  []DeviceSource{source},
		Identity: &fakeIdentity{},
		Planner: fakePlanner{plan: func(records []planner.Record) ([]planner.Item, error) {
			return []planner.Item{renameItem(records[0], "NEW")}, nil
		}},
		Ledger: intentLedger,
	})

	results, err := service.Reconcile(context.Background(), false)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if got, want := results[0].Action, ActionPlanned; got != want {
		t.Errorf("action = %q, want %q", got, want)
	}
	if source.renameCount != 0 {
		t.Errorf("renames = %d, want 0", source.renameCount)
	}
	if intentLedger.prepareCount != 0 || intentLedger.observeCount != 0 {
		t.Errorf("plan mutated ledger: %#v", intentLedger)
	}
}

func TestReconcileSeparatesProviderNamespaces(t *testing.T) {
	t.Parallel()

	source := &fakeSource{name: "jamf", devices: []domain.Device{
		{
			Namespace:    "computers",
			ID:           "shared-id",
			SerialNumber: "COMPUTER-SERIAL",
			CurrentName:  "OLD-COMPUTER",
			Platform:     "macos",
		},
		{
			Namespace:    "mobile_devices",
			ID:           "shared-id",
			SerialNumber: "MOBILE-SERIAL",
			CurrentName:  "OLD-MOBILE",
			Platform:     "ios",
		},
	}}
	intentLedger, err := state.Open(state.NewMemoryStore())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	service := newTestService(t, Options{
		Sources: []DeviceSource{source},
		Planner: fakePlanner{plan: func(records []planner.Record) ([]planner.Item, error) {
			items := make([]planner.Item, len(records))
			for index, record := range records {
				items[index] = renameItem(record, "NEW-"+record.Device.Namespace)
			}
			return items, nil
		}},
		Ledger: intentLedger,
	})

	var logs bytes.Buffer
	service.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	results := mustReconcile(t, service, true)
	if got, want := len(results), 2; got != want {
		t.Fatalf("results = %d, want %d", got, want)
	}
	for index, result := range results {
		if got, want := result.Action, ActionSubmitted; got != want {
			t.Errorf("result %d action = %q, want %q", index, got, want)
		}
	}
	source.mutex.Lock()
	renamed := append([]domain.Device(nil), source.renamed...)
	source.mutex.Unlock()
	if got, want := len(renamed), 2; got != want {
		t.Fatalf("renamed devices = %d, want %d", got, want)
	}
	namespaces := []string{renamed[0].Namespace, renamed[1].Namespace}
	slices.Sort(namespaces)
	if got, want := namespaces, []string{"computers", "mobile_devices"}; !reflect.DeepEqual(got, want) {
		t.Errorf("renamed namespaces = %#v, want %#v", got, want)
	}
	intents := intentLedger.Snapshot()
	if got, want := len(intents), 2; got != want {
		t.Fatalf("rename intents = %d, want %d", got, want)
	}
	if got, want := []string{intents[0].Namespace, intents[1].Namespace}, []string{"computers", "mobile_devices"}; !reflect.DeepEqual(got, want) {
		t.Errorf("intent namespaces = %#v, want %#v", got, want)
	}

	var completed int
	decoder := json.NewDecoder(&logs)
	for decoder.More() {
		var record struct {
			Message        string `json:"msg"`
			Progress       bool
			Current, Total int
		}
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		if record.Progress && record.Message == "Applying device names" {
			if record.Total != len(results) {
				t.Fatalf("total %d, results %d", record.Total, len(results))
			}
			completed = record.Current
		}
	}
	if completed != len(results) {
		t.Fatalf("completed renames: %v", completed)
	}
}

func TestReconcileRefreshesPrimaryUserImmediatelyAndStableDetailsOnTTL(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.July, 31, 0, 0, 0, 0, time.UTC)
	source := &fakeSource{name: "fixture"}
	identity := &fakeIdentity{}
	var planned [][]planner.Record
	service := newTestService(t, Options{
		Sources:  []DeviceSource{source},
		Identity: identity,
		Planner: fakePlanner{plan: func(records []planner.Record) ([]planner.Item, error) {
			planned = append(planned, append([]planner.Record(nil), records...))
			return []planner.Item{unmanagedItem(records[0])}, nil
		}},
		Ledger:           &spyLedger{},
		DeviceDetailsTTL: 10 * time.Minute,
		IdentityTTL:      time.Hour,
		Now:              func() time.Time { return now },
	})

	source.devices = []domain.Device{fixtureDevice("FIRST", "MODEL-A", "user-1")}
	mustReconcile(t, service, false)
	now = now.Add(time.Minute)
	source.devices = []domain.Device{fixtureDevice("SECOND", "MODEL-B", "user-1")}
	mustReconcile(t, service, false)
	now = now.Add(time.Minute)
	source.devices = []domain.Device{fixtureDevice("THIRD", "MODEL-C", "user-2")}
	mustReconcile(t, service, false)
	now = now.Add(9 * time.Minute)
	source.devices = []domain.Device{fixtureDevice("FOURTH", "MODEL-D", "user-2")}
	mustReconcile(t, service, false)

	if got, want := len(identity.calls), 2; got != want {
		t.Fatalf("identity calls = %d, want %d", got, want)
	}
	if got, want := identity.calls, [][]string{{"user-1"}, {"user-2"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("identity identifiers = %#v, want %#v", got, want)
	}
	if got, want := planned[1][0].Device.CurrentName, "SECOND"; got != want {
		t.Errorf("current name before details TTL = %q, want %q", got, want)
	}
	if got, want := planned[1][0].Device.Model, "MODEL-A"; got != want {
		t.Errorf("model before details TTL = %q, want %q", got, want)
	}
	if got, want := planned[2][0].Device.Model, "MODEL-C"; got != want {
		t.Errorf("model after primary user change = %q, want %q", got, want)
	}
	if got, want := planned[3][0].Device.Model, "MODEL-C"; got != want {
		t.Errorf("model before refreshed TTL = %q, want %q", got, want)
	}

	now = now.Add(time.Minute)
	source.devices = []domain.Device{fixtureDevice("FIFTH", "MODEL-E", "user-2")}
	mustReconcile(t, service, false)
	if got, want := planned[4][0].Device.Model, "MODEL-E"; got != want {
		t.Errorf("model at details TTL = %q, want %q", got, want)
	}
}

func TestReconcileDoesNotResubmitAcceptedRename(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.July, 31, 0, 0, 0, 0, time.UTC)
	desiredName := "NEW"
	source := &fakeSource{name: "fixture", devices: []domain.Device{fixtureDevice("OLD", "MODEL", "unit")}}
	store := state.NewMemoryStore()
	intentLedger, err := state.Open(store)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	service := newTestService(t, Options{
		Sources: []DeviceSource{source},
		Planner: fakePlanner{plan: func(records []planner.Record) ([]planner.Item, error) {
			if records[0].Device.CurrentName == desiredName {
				return []planner.Item{unchangedItem(records[0], desiredName)}, nil
			}
			return []planner.Item{renameItem(records[0], desiredName)}, nil
		}},
		Ledger:           intentLedger,
		RenameRetryAfter: 10 * time.Minute,
		Now:              func() time.Time { return now },
	})

	first := mustReconcile(t, service, true)
	if got, want := first[0].Action, ActionSubmitted; got != want {
		t.Fatalf("first action = %q, want %q", got, want)
	}
	now = now.Add(time.Minute)
	second := mustReconcile(t, service, true)
	if got, want := second[0].Action, ActionPending; got != want {
		t.Fatalf("second action = %q, want %q", got, want)
	}
	if got, want := source.renameCount, 1; got != want {
		t.Fatalf("renames during cooldown = %d, want %d", got, want)
	}

	now = now.Add(9 * time.Minute)
	third := mustReconcile(t, service, true)
	if got, want := third[0].Action, ActionPending; got != want {
		t.Fatalf("action after cooldown = %q, want %q", got, want)
	}
	desiredName = "OTHER"
	now = now.Add(time.Minute)
	fourth := mustReconcile(t, service, true)
	if got, want := fourth[0].Action, ActionSubmitted; got != want {
		t.Fatalf("changed desired action = %q, want %q", got, want)
	}
	if got, want := source.renameCount, 2; got != want {
		t.Fatalf("total renames = %d, want %d", got, want)
	}

	source.devices[0].CurrentName = "OTHER"
	now = now.Add(time.Minute)
	mustReconcile(t, service, true)
	if intents := intentLedger.Snapshot(); len(intents) != 0 {
		t.Errorf("observed rename intents = %#v, want none", intents)
	}
}

func TestReconcileInvalidPlanPreservesPendingCooldown(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.July, 31, 0, 0, 0, 0, time.UTC)
	status := planner.StatusRename
	source := &fakeSource{name: "fixture", devices: []domain.Device{fixtureDevice("OLD", "MODEL", "unit")}}
	intentLedger, err := state.Open(state.NewMemoryStore())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	service := newTestService(t, Options{
		Sources: []DeviceSource{source},
		Planner: fakePlanner{plan: func(records []planner.Record) ([]planner.Item, error) {
			item := renameItem(records[0], "NEW")
			item.Status = status
			return []planner.Item{item}, nil
		}},
		Ledger:           intentLedger,
		RenameRetryAfter: 10 * time.Minute,
		Now:              func() time.Time { return now },
	})

	mustReconcile(t, service, true)
	status = planner.StatusInvalid
	now = now.Add(time.Minute)
	mustReconcile(t, service, true)
	status = planner.StatusRename
	now = now.Add(time.Minute)
	results := mustReconcile(t, service, true)
	if got, want := results[0].Action, ActionPending; got != want {
		t.Errorf("action after transient invalid plan = %q, want %q", got, want)
	}
	if got, want := source.renameCount, 1; got != want {
		t.Errorf("renames after transient invalid plan = %d, want %d", got, want)
	}
}

func TestFinalRejectionDoesNotAdvertiseAnotherAttempt(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		code, limit int
	}{{http.StatusBadRequest, 3}, {http.StatusServiceUnavailable, 1}} {
		t.Run(http.StatusText(test.code), func(t *testing.T) {
			source := &fakeSource{
				name:      "fixture",
				devices:   []domain.Device{fixtureDevice("OLD", "MODEL", "unit")},
				renameErr: statusError{status: test.code},
			}
			intentLedger, err := state.Open(state.NewMemoryStore())
			if err != nil {
				t.Fatalf("Open() error = %v", err)
			}
			service := newTestService(t, Options{
				Sources: []DeviceSource{source},
				Planner: fakePlanner{plan: func(records []planner.Record) ([]planner.Item, error) {
					return []planner.Item{renameItem(records[0], "NEW")}, nil
				}},
				Ledger: intentLedger, RenameMaxAttempts: test.limit,
			})

			results, reconcileErr := service.Reconcile(context.Background(), true)
			if reconcileErr == nil {
				t.Fatal("Reconcile() error = nil, want rename error")
			}
			if got, want := results[0].Action, ActionFailed; got != want || !results[0].RetryAt.IsZero() {
				t.Errorf("final attempt = %+v, want failed without retry", results[0])
			}
			results, _ = service.Reconcile(context.Background(), true)
			if got, want := source.renameCount, 1; got != want {
				t.Errorf("renames after permanent failure = %d, want %d", got, want)
			}
			if got, want := results[0].Action, ActionFailed; got != want || !results[0].RetryAt.IsZero() {
				t.Errorf("subsequent action = %q, want %q", got, want)
			}
		})
	}
}

func TestReconcileRetriesAuthorizationFailureAfterCooldown(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.July, 31, 0, 0, 0, 0, time.UTC)
	source := &fakeSource{
		name:      "fixture",
		devices:   []domain.Device{fixtureDevice("OLD", "MODEL", "unit")},
		renameErr: statusError{status: http.StatusForbidden},
	}
	intentLedger, err := state.Open(state.NewMemoryStore())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	service := newTestService(t, Options{
		Sources: []DeviceSource{source},
		Planner: fakePlanner{plan: func(records []planner.Record) ([]planner.Item, error) {
			return []planner.Item{renameItem(records[0], "NEW")}, nil
		}},
		Ledger:           intentLedger,
		RenameRetryAfter: 10 * time.Minute,
		Now:              func() time.Time { return now },
	})

	results, reconcileErr := service.Reconcile(context.Background(), true)
	if reconcileErr == nil {
		t.Fatal("Reconcile() error = nil, want authorization error")
	}
	if got, want := results[0].Action, ActionPending; got != want {
		t.Errorf("authorization action = %q, want %q", got, want)
	}
	source.renameErr = nil
	now = now.Add(10 * time.Minute)
	results = mustReconcile(t, service, true)
	if got, want := results[0].Action, ActionSubmitted; got != want {
		t.Errorf("recovered action = %q, want %q", got, want)
	}
	if got, want := source.renameCount, 2; got != want {
		t.Errorf("renames after recovery = %d, want %d", got, want)
	}
}

func TestInterruptedFinalRenameWaitsForInventoryBeforeRetry(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"OLD", "NEW"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			now := time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC)
			store, err := state.NewFileStore(t.TempDir() + "/state.json")
			if err != nil {
				t.Fatal(err)
			}
			source := &fakeSource{
				name: "fixture", devices: []domain.Device{fixtureDevice("OLD", "MODEL", "unit")},
				afterRename: cancel, renameErr: errors.Join(errors.New("submit rename"), context.Canceled),
			}
			start := func() *Service {
				t.Helper()
				ledger, err := state.Open(store)
				if err != nil {
					t.Fatal(err)
				}
				return newTestService(t, Options{
					Sources: []DeviceSource{source},
					Planner: fakePlanner{plan: func(records []planner.Record) ([]planner.Item, error) {
						if records[0].Device.CurrentName == "NEW" {
							return []planner.Item{unchangedItem(records[0], "NEW")}, nil
						}
						return []planner.Item{renameItem(records[0], "NEW")}, nil
					}},
					Ledger: ledger, RenameMaxAttempts: 1, RenameRetryAfter: time.Hour,
					Now: func() time.Time { return now },
				})
			}
			results, err := start().Reconcile(ctx, true)
			if !errors.Is(err, context.Canceled) || results[0].Action != ActionPending || !results[0].RetryAt.Equal(now.Add(time.Hour)) {
				t.Fatalf("interrupted submission = %+v, err %v", results, err)
			}
			source.afterRename, source.renameErr = nil, nil
			now = now.Add(30 * time.Minute)
			if got := mustReconcile(t, start(), true); got[0].Action != ActionPending || source.renameCount != 1 {
				t.Fatalf("resubmitted during cooldown: %+v", got)
			}
			source.devices[0].CurrentName = name
			now = now.Add(30 * time.Minute)
			got := mustReconcile(t, start(), true)
			if name == "NEW" {
				if intents, err := store.Load(); err != nil || len(intents) != 0 || source.renameCount != 1 {
					t.Fatalf("confirmed rename: calls=%d intents=%+v, err %v", source.renameCount, intents, err)
				}
			} else if got[0].Action != ActionSubmitted || got[0].Attempts != 1 || source.renameCount != 2 {
				t.Fatalf("retry after restart: %+v, calls=%d", got, source.renameCount)
			}
		})
	}
}

func TestCancellationLeavesQueuedDevicesEligibleAfterRestart(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	store := state.NewMemoryStore()
	source := &fakeSource{name: "fixture", afterRename: cancel, devices: []domain.Device{
		{Namespace: "devices", ID: "1", SerialNumber: "SERIAL-1", CurrentName: "OLD-1", Platform: "macos"},
		{Namespace: "devices", ID: "2", SerialNumber: "SERIAL-2", CurrentName: "OLD-2", Platform: "macos"},
	}}
	start := func() *Service {
		ledger, err := state.Open(store)
		if err != nil {
			t.Fatal(err)
		}
		return newTestService(t, Options{
			Sources: []DeviceSource{source},
			Planner: fakePlanner{plan: func(records []planner.Record) ([]planner.Item, error) {
				return []planner.Item{renameItem(records[0], "NEW-1"), renameItem(records[1], "NEW-2")}, nil
			}},
			Ledger: ledger, Concurrency: 1, RenameMaxAttempts: 1,
		})
	}
	first, err := start().Reconcile(ctx, true)
	if !errors.Is(err, context.Canceled) || first[0].Action != ActionSubmitted || first[1].Action != ActionPlanned || first[1].Attempts != 0 {
		t.Errorf("interrupted results = %+v, err = %v", first, err)
	}
	source.afterRename = nil
	second := mustReconcile(t, start(), true)
	if second[0].Action != ActionPending || second[1].Action != ActionSubmitted || second[1].Attempts != 1 || len(source.renamed) != 2 || source.renamed[1].ID != "2" {
		t.Fatalf("after restart = %+v, renamed = %+v", second, source.renamed)
	}
}

type fakeSource struct {
	mutex       sync.Mutex
	name        string
	devices     []domain.Device
	renameErr   error
	renameCount int
	afterRename func()
	renamed     []domain.Device
}

func (s *fakeSource) Name() string {
	return s.name
}

func (s *fakeSource) ListDevices(context.Context) ([]domain.Device, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]domain.Device(nil), s.devices...), nil
}

func (s *fakeSource) Rename(_ context.Context, device domain.Device, _ string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.renameCount++
	s.renamed = append(s.renamed, device)
	if s.afterRename != nil {
		s.afterRename()
	}
	return s.renameErr
}

func (*fakeSource) StatusCode(err error) (int, bool) {
	statusErr, ok := errors.AsType[statusError](err)
	if !ok {
		return 0, false
	}
	return statusErr.status, true
}

type statusError struct {
	status int
}

func (e statusError) Error() string {
	return http.StatusText(e.status)
}

type fakeIdentity struct {
	mutex sync.Mutex
	calls [][]string
}

func (r *fakeIdentity) ResolveUsers(
	_ context.Context,
	identifiers []string,
	_ map[string][]string,
	_ int,
) (map[string]domain.User, error) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.calls = append(r.calls, append([]string(nil), identifiers...))
	users := make(map[string]domain.User, len(identifiers))
	for _, identifier := range identifiers {
		users[identifier] = domain.User{
			Present:           true,
			ID:                "object-" + identifier,
			MailNickname:      identifier,
			UserPrincipalName: identifier + "@example.invalid",
		}
	}
	return users, nil
}

type fakePlanner struct {
	plan func([]planner.Record) ([]planner.Item, error)
}

func (p fakePlanner) Plan(records []planner.Record) ([]planner.Item, error) {
	return p.plan(records)
}

type spyLedger struct {
	err          error
	prepareCount int
	observeCount int
}

func (l *spyLedger) Prepare(
	state.Key,
	string,
	string,
	string,
	time.Time,
	time.Duration,
	int,
) (state.Decision, error) {
	l.prepareCount++
	return state.Decision{Disposition: state.DispositionSubmit, Attempts: 1}, l.err
}

func (*spyLedger) MarkFailed(state.Key, string, string, string) error {
	return nil
}

func (*spyLedger) MarkRetrying(state.Key, string, string, string) error {
	return nil
}

func (*spyLedger) MarkSubmitted(state.Key, string, string) error {
	return nil
}

func (l *spyLedger) Observe(state.Key, string, string) (bool, error) {
	l.observeCount++
	return false, l.err
}

func newTestService(t *testing.T, options Options) *Service {
	t.Helper()
	if options.DeviceDetailsTTL == 0 {
		options.DeviceDetailsTTL = time.Hour
	}
	if options.IdentityTTL == 0 {
		options.IdentityTTL = time.Hour
	}
	if options.RenameRetryAfter == 0 {
		options.RenameRetryAfter = time.Hour
	}
	if options.RenameMaxAttempts == 0 {
		options.RenameMaxAttempts = 3
	}
	if options.Concurrency == 0 {
		options.Concurrency = 2
	}
	service, err := New(options)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return service
}

func fixtureDevice(name, model, userID string) domain.Device {
	return domain.Device{
		ID:           "device-1",
		Namespace:    "devices",
		SerialNumber: "SERIAL-1",
		CurrentName:  name,
		Platform:     "macos",
		Model:        model,
		UserID:       userID,
	}
}

func renameItem(record planner.Record, desiredName string) planner.Item {
	return planner.Item{
		Source:       record.Device.Source,
		Namespace:    record.Device.Namespace,
		ID:           record.Device.ID,
		SerialNumber: record.Device.SerialNumber,
		Platform:     record.Device.Platform,
		CurrentName:  record.Device.CurrentName,
		DesiredName:  desiredName,
		User:         record.User.UserPrincipalName,
		Rule:         "fixture-rule",
		Status:       planner.StatusRename,
		Reason:       "name differs",
	}
}

func unchangedItem(record planner.Record, desiredName string) planner.Item {
	item := renameItem(record, desiredName)
	item.Status = planner.StatusUnchanged
	item.Reason = "name already matches"
	return item
}

func unmanagedItem(record planner.Record) planner.Item {
	return planner.Item{
		Source:       record.Device.Source,
		Namespace:    record.Device.Namespace,
		ID:           record.Device.ID,
		SerialNumber: record.Device.SerialNumber,
		Platform:     record.Device.Platform,
		CurrentName:  record.Device.CurrentName,
		User:         record.User.UserPrincipalName,
		Status:       planner.StatusUnmanaged,
	}
}

func mustReconcile(t *testing.T, service *Service, apply bool) []Result {
	t.Helper()
	results, err := service.Reconcile(context.Background(), apply)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	return results
}

func TestStateFailureRetainsDeviceResults(t *testing.T) {
	for _, rename := range []bool{false, true} {
		source := &fakeSource{name: "fixture", devices: []domain.Device{fixtureDevice("CURRENT", "Model", "")}}
		failure := errors.New("state unavailable")
		service := newTestService(t, Options{
			Sources: []DeviceSource{source}, Ledger: &spyLedger{err: failure},
			Planner: fakePlanner{plan: func(records []planner.Record) ([]planner.Item, error) {
				item := unchangedItem(records[0], "CURRENT")
				if rename {
					item = renameItem(records[0], "DESIRED")
				}
				return []planner.Item{item}, nil
			}},
		})
		results, err := service.Reconcile(t.Context(), true)
		if !errors.Is(err, failure) || len(results) != 1 || results[0].Error != failure.Error() || source.renameCount != 0 {
			t.Fatalf("rename %t: results=%#v error=%v writes=%d", rename, results, err, source.renameCount)
		}
	}
}

func TestListDevicesCancelsAndWaitsForSources(t *testing.T) {
	t.Parallel()
	started, stopped := make(chan struct{}), make(chan struct{})
	failure := errors.New("inventory unavailable")
	slow := &inventorySource{name: "slow", list: func(ctx context.Context) ([]domain.Device, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return nil, ctx.Err()
	}}
	broken := &inventorySource{name: "broken", list: func(ctx context.Context) ([]domain.Device, error) {
		select {
		case <-started:
			return nil, failure
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	service := &Service{sources: []DeviceSource{slow, broken}, logger: slog.New(slog.DiscardHandler)}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	devices, err := service.listDevices(ctx)
	if ctx.Err() != nil {
		t.Fatal("sources did not cancel before the parent deadline")
	}
	if !errors.Is(err, failure) || devices != nil {
		t.Fatalf("listDevices() = %v, %v; want no snapshot and inventory error", devices, err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("listDevices returned before its other source stopped")
	}
}

type inventorySource struct {
	fakeSource
	list func(context.Context) ([]domain.Device, error)
}

func (s *inventorySource) ListDevices(ctx context.Context) ([]domain.Device, error) {
	return s.list(ctx)
}

func TestListDevicesKeepsSourceOrder(t *testing.T) {
	t.Parallel()
	ready := make(chan struct{})
	first := &inventorySource{name: "first", list: func(ctx context.Context) ([]domain.Device, error) {
		select {
		case <-ready:
			return []domain.Device{{ID: "1", Namespace: "computers"}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	second := &inventorySource{name: "second", list: func(context.Context) ([]domain.Device, error) {
		close(ready)
		return []domain.Device{{ID: "2", Namespace: "computers"}}, nil
	}}
	service := &Service{sources: []DeviceSource{first, second}, logger: slog.New(slog.DiscardHandler)}
	devices, err := service.listDevices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.Device{{ID: "1", Namespace: "computers", Source: "first"}, {ID: "2", Namespace: "computers", Source: "second"}}
	if !reflect.DeepEqual(devices, want) {
		t.Fatalf("devices = %#v, want %#v", devices, want)
	}
}
