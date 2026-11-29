package processor

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/tphakala/birdnet-go/internal/classifier"
	"github.com/tphakala/birdnet-go/internal/conf"
	"github.com/tphakala/birdnet-go/internal/datastore/mocks"
	"github.com/tphakala/birdnet-go/internal/detection"
	"github.com/tphakala/birdnet-go/internal/errors"
)

const (
	consensusSpecies = "Parus major"
	consensusCommon  = "Great Tit"
	consensusSource  = "src1"
	birdNETModel     = "BirdNET_V2.4"
)

var (
	firstDailyAt = time.Date(2026, 6, 11, 8, 0, 0, 0, time.UTC)
	consensusDay = firstDailyAt.Format(time.DateOnly)
)

// dbResult is what the datastore reports for the species today.
type dbResult struct {
	count int64
	err   error
}

// newConsensusSettings returns settings with the rule turned on. It ships off by
// default (see TestFirstDailyConsensusDisabledByDefault), so every case that
// exercises the rule must opt in explicitly.
func newConsensusSettings() *conf.Settings {
	settings := &conf.Settings{}
	settings.BirdNET.Threshold = 0.5
	settings.Realtime.FirstDailyConsensus.Enabled = true
	settings.Realtime.FirstDailyConsensus.BatEnabled = true
	return settings
}

// newConsensusDetection builds a pending detection from per-model best scores.
func newConsensusDetection(modelID, rawLabel string, confidences map[string]float64) *PendingDetection {
	contributions := make(map[string]ModelContribution, len(confidences))
	for id, confidence := range confidences {
		contributions[id] = ModelContribution{HitCount: 1, MaxConfidence: confidence}
	}
	return &PendingDetection{
		Detection: Detections{
			Result: detection.Result{
				Timestamp: firstDailyAt,
				Species: detection.Species{
					CommonName:     consensusCommon,
					ScientificName: consensusSpecies,
				},
				RawLabel: rawLabel,
			},
		},
		Source:             consensusSource,
		BestModelID:        modelID,
		ModelContributions: contributions,
	}
}

// markSpeciesShared seeds the model-support memo so the gate behaves as if every
// active bird model knows the species. The support lookup itself is covered by
// TestSpeciesSharedByBirdModels in the classifier package; seeding it here keeps
// these cases focused on the gate's own decisions.
func markSpeciesShared(p *Processor, shared bool) {
	p.firstDaily.storeSupport(firstDailySupportKey(nil, consensusSpecies), shared)
}

// markSpeciesSharedBat is markSpeciesShared's bat-family counterpart: it seeds
// the memo under the key speciesSharedByActiveModels uses when isBat is true.
func markSpeciesSharedBat(p *Processor, shared bool) {
	p.firstDaily.storeSupport("bat|"+firstDailySupportKey(nil, consensusSpecies), shared)
}

// markMemo seeds the per-day answer warmFirstDailyAcceptance would have left.
func markMemo(p *Processor, accepted bool) {
	if accepted {
		p.firstDaily.markAccepted(consensusDay, consensusSpecies)
		return
	}
	p.firstDaily.markAbsent(consensusDay, consensusSpecies)
}

// expectSpeciesCount wires a datastore that answers the "already accepted today"
// query exactly once.
func expectSpeciesCount(t *testing.T, db *dbResult) *mocks.MockDetectionRepository {
	t.Helper()
	ds := mocks.NewMockDetectionRepository(t)
	ds.EXPECT().
		GetBySpecies(mock.Anything, consensusSpecies, consensusDay, "", 0, 1, 0).
		Return(nil, db.count, db.err).
		Once()
	return ds
}

// pendingDue puts item in the pending map with a deadline already passed, which
// is the set warmFirstDailyAcceptance considers.
func pendingDue(item *PendingDetection) map[string]PendingDetection {
	item.FlushDeadline = firstDailyAt.Add(-time.Second)
	return map[string]PendingDetection{pendingKeyForDetection(consensusSource, &item.Detection): *item}
}

func TestShouldDiscardFirstDailyDetection(t *testing.T) {
	t.Parallel()

	const perch = classifier.RegistryIDPerchV2

	// memo is the per-day answer warmFirstDailyAcceptance would have left behind:
	// nil means it could not resolve one, which the gate must fail open on.
	accepted, absent := true, false

	tests := []struct {
		name        string
		confidences map[string]float64
		modelID     string
		rawLabel    string
		shared      bool
		memo        *bool
		wantDiscard bool
	}{
		{
			name:        "first daily detection confirmed by two models is accepted",
			confidences: map[string]float64{birdNETModel: 0.8, perch: 0.7},
			modelID:     birdNETModel,
			shared:      true,
			memo:        &absent,
		},
		{
			name:        "first daily detection with only one model is discarded",
			confidences: map[string]float64{birdNETModel: 0.8},
			modelID:     birdNETModel,
			shared:      true,
			memo:        &absent,
			wantDiscard: true,
		},
		{
			name:        "second model below its normal threshold does not confirm",
			confidences: map[string]float64{birdNETModel: 0.8, perch: 0.3},
			modelID:     birdNETModel,
			shared:      true,
			memo:        &absent,
			wantDiscard: true,
		},
		{
			name:        "later detection the same day is accepted",
			confidences: map[string]float64{birdNETModel: 0.8},
			modelID:     birdNETModel,
			shared:      true,
			memo:        &accepted,
		},
		{
			name:        "an unresolved memo fails open",
			confidences: map[string]float64{birdNETModel: 0.8},
			modelID:     birdNETModel,
			shared:      true,
		},
		{
			name:        "species not shared by every active bird model is untouched",
			confidences: map[string]float64{birdNETModel: 0.8},
			modelID:     birdNETModel,
			memo:        &absent,
		},
		{
			// Mirrors "first daily detection with only one model is discarded":
			// bats get the same two-model rule once two bat models share the
			// species, which the production codebase cannot produce today (there
			// is exactly one bat model slot) but the gate must still apply it
			// correctly if that ever changes.
			name:        "bat detection with only one model is discarded when two bat models share the species",
			confidences: map[string]float64{classifier.RegistryIDBat: 0.8},
			modelID:     classifier.RegistryIDBat,
			shared:      true,
			memo:        &absent,
			wantDiscard: true,
		},
		{
			// Mirrors "species not shared by every active bird model is
			// untouched": today's real topology, where only one bat model can be
			// active, so the quorum of two is never met and the rule degrades to
			// normal single-model behaviour.
			name:        "bat detection not shared by two bat models is untouched",
			confidences: map[string]float64{classifier.RegistryIDBat: 0.8},
			modelID:     classifier.RegistryIDBat,
			memo:        &absent,
		},
		{
			name:        "non-species sound classes are untouched",
			confidences: map[string]float64{perch: 0.8},
			modelID:     perch,
			rawLabel:    "power_tool",
			shared:      true,
			memo:        &absent,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// No datastore: the gate must decide entirely from memory.
			p := &Processor{}
			if classifier.IsBatCapableModel(tt.modelID) {
				markSpeciesSharedBat(p, tt.shared)
			} else {
				markSpeciesShared(p, tt.shared)
			}
			if tt.memo != nil {
				markMemo(p, *tt.memo)
			}

			discard, reason := p.shouldDiscardFirstDailyDetection(
				newConsensusDetection(tt.modelID, tt.rawLabel, tt.confidences), newConsensusSettings())

			assert.Equal(t, tt.wantDiscard, discard)
			if tt.wantDiscard {
				assert.Equal(t, reasonFirstDailyConsensus, reason)
			} else {
				assert.Empty(t, reason)
			}
		})
	}
}

func TestCountConfirmingModels_ActionOnlyConfigUsesGlobalThreshold(t *testing.T) {
	t.Parallel()

	settings := newConsensusSettings()
	settings.Realtime.Species.Config = map[string]conf.SpeciesConfig{
		"great tit": {Actions: []conf.SpeciesAction{{Type: "ExecuteCommand"}}},
	}
	item := newConsensusDetection(birdNETModel, "", map[string]float64{
		birdNETModel:                 0.8,
		classifier.RegistryIDPerchV2: 0.3,
	})

	assert.Equal(t, 1, (&Processor{}).countConfirmingModels(settings, item, false))
}

func TestShouldDiscardFirstDailyDetection_TrustedModels(t *testing.T) {
	t.Parallel()

	const plusV3 = classifier.RegistryIDBirdNETPlusV3

	tests := []struct {
		name        string
		trusted     []string
		confidences map[string]float64
		wantDiscard bool
	}{
		{name: "empty list applies the rule to every model", confidences: map[string]float64{plusV3: 0.8}, wantDiscard: true},
		{name: "trusted model alone is accepted", trusted: []string{conf.ModelIDBirdNETPlusV3}, confidences: map[string]float64{plusV3: 0.8}},
		{name: "catalog spelling is accepted", trusted: []string{conf.ModelIDBirdNETPlusV3Catalog}, confidences: map[string]float64{plusV3: 0.8}},
		{name: "trusted model below its normal threshold", trusted: []string{conf.ModelIDBirdNETPlusV3}, confidences: map[string]float64{birdNETModel: 0.8, plusV3: 0.3}, wantDiscard: true},
		{name: "trusted model confirms when the other model misses its threshold", trusted: []string{conf.ModelIDBirdNETPlusV3}, confidences: map[string]float64{birdNETModel: 0.3, plusV3: 0.8}},
		{name: "other models still need confirmation", trusted: []string{conf.ModelIDBirdNETPlusV3}, confidences: map[string]float64{birdNETModel: 0.8}, wantDiscard: true},
		{name: "BirdNET v3.0 is a separate model", trusted: []string{conf.ModelIDBirdNETPlusV3}, confidences: map[string]float64{classifier.RegistryIDBirdNETV3: 0.8}, wantDiscard: true},
		{name: "unknown alias trusts nothing", trusted: []string{"no_such_model"}, confidences: map[string]float64{plusV3: 0.8}, wantDiscard: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := &Processor{}
			markSpeciesShared(p, true)
			markMemo(p, false)
			settings := newConsensusSettings()
			settings.Realtime.FirstDailyConsensus.TrustedModels = tt.trusted

			discard, _ := p.shouldDiscardFirstDailyDetection(newConsensusDetection(plusV3, "", tt.confidences), settings)

			assert.Equal(t, tt.wantDiscard, discard)
		})
	}
}

func TestShouldDiscardFirstDailyDetection_Whitelist(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		whitelist []string
	}{
		{name: "common name case insensitive", whitelist: []string{"great tit"}},
		{name: "scientific name case insensitive", whitelist: []string{"PARUS MAJOR"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := &Processor{}
			markSpeciesShared(p, true)
			markMemo(p, false)
			item := newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8})

			discard, _ := p.shouldDiscardFirstDailyDetection(item, newConsensusSettings())
			require.True(t, discard, "the fixture must trigger the consensus gate without an exemption")

			settings := newConsensusSettings()
			settings.Realtime.FirstDailyConsensus.Whitelist = tt.whitelist
			discard, reason := p.shouldDiscardFirstDailyDetection(item, settings)

			assert.False(t, discard)
			assert.Empty(t, reason)
		})
	}
}

// TestShouldDiscardFirstDailyDetection_DynamicThreshold covers the exception for
// a species whose bar dynamic thresholding has actually lowered: the operator
// asked for a more permissive gate, so one model is enough. An expired
// adjustment no longer counts as lowering it.
func TestShouldDiscardFirstDailyDetection_DynamicThreshold(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		timerOffset time.Duration
		wantDiscard bool
	}{
		{name: "active adjustment lowers the bar", timerOffset: time.Hour},
		{name: "expired adjustment does not", timerOffset: -time.Hour, wantDiscard: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			settings := newConsensusSettings()
			settings.Realtime.DynamicThreshold.Enabled = true
			settings.Realtime.DynamicThreshold.Min = 0.1

			p := &Processor{
				DynamicThresholds: map[string]*DynamicThreshold{
					"great tit": {Level: 2, Timer: time.Now().Add(tt.timerOffset)},
				},
			}
			markSpeciesShared(p, true)
			markMemo(p, false)

			discard, _ := p.shouldDiscardFirstDailyDetection(
				newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8}), settings)

			assert.Equal(t, tt.wantDiscard, discard)
		})
	}
}

func TestFirstDailyConsensusDefersApprovalUntilNextCycle(t *testing.T) {
	for _, approvalFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "gate first", true: "approval first"}[approvalFirst], func(t *testing.T) {
			p := &Processor{Repo: mocks.NewMockDetectionRepository(t)}
			markSpeciesShared(p, true)
			markMemo(p, false)
			item := newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8})

			if approvalFirst {
				p.noteAcceptedDetection(item)
			}
			discard, _ := p.shouldDiscardFirstDailyDetection(item, newConsensusSettings())
			if !approvalFirst {
				p.noteAcceptedDetection(item)
			}
			assert.True(t, discard, "same-cycle verdict must not depend on map iteration order")

			p.warmFirstDailyAcceptance(firstDailyAt, newConsensusSettings())
			discard, _ = p.shouldDiscardFirstDailyDetection(item, newConsensusSettings())
			assert.False(t, discard, "the approval must become visible next cycle")
		})
	}
}

// TestFirstDailyConsensusRetainsTwoDays pins the midnight behaviour. Detections
// either side of midnight are pending at the same time and the flush loop walks
// them in map order, so a late previous-day entry must not evict the new day's
// answers. Older days are still dropped, so the map cannot grow unbounded.
func TestFirstDailyConsensusRetainsTwoDays(t *testing.T) {
	t.Parallel()

	var c firstDailyConsensus
	c.markAccepted("2026-06-11", consensusSpecies)
	c.markAccepted("2026-06-12", consensusSpecies)

	accepted, settled := c.acceptedToday("2026-06-12", consensusSpecies)
	require.True(t, settled)
	assert.True(t, accepted)

	accepted, settled = c.acceptedToday("2026-06-11", consensusSpecies)
	require.True(t, settled, "the previous day must survive alongside the current one")
	assert.True(t, accepted)

	c.markAccepted("2026-06-13", consensusSpecies)
	_, settled = c.acceptedToday("2026-06-11", consensusSpecies)
	assert.False(t, settled, "only the two most recent days are retained")
}

// TestFirstDailyConsensusPreviousDayDoesNotEvictToday is the regression test for
// the fail-closed path this ordering created: a species accepted just after
// midnight, its memo wiped by a still-pending previous-day entry, then re-queried
// before the asynchronous write lands — returning zero and gating the species'
// next detection, the exact outcome the positive memo exists to prevent.
func TestFirstDailyConsensusPreviousDayDoesNotEvictToday(t *testing.T) {
	t.Parallel()

	var c firstDailyConsensus
	c.markAccepted("2026-06-12", consensusSpecies)

	// A leftover entry from before midnight is evaluated next.
	_, _ = c.acceptedToday("2026-06-11", consensusSpecies)

	accepted, settled := c.acceptedToday("2026-06-12", consensusSpecies)
	require.True(t, settled, "today's acceptance must survive a previous-day lookup")
	assert.True(t, accepted)
}

// TestFirstDailyConsensusAbsenceNeverDowngradesAcceptance pins the other half of
// that failure: approval is asynchronous, so a query issued moments after one can
// still legitimately see zero rows, and caching that would gate the species next
// time.
func TestFirstDailyConsensusAbsenceNeverDowngradesAcceptance(t *testing.T) {
	t.Parallel()

	var c firstDailyConsensus
	c.markAccepted(consensusDay, consensusSpecies)
	c.markAbsent(consensusDay, consensusSpecies)

	accepted, settled := c.acceptedToday(consensusDay, consensusSpecies)
	require.True(t, settled)
	assert.True(t, accepted, "a stale zero-row answer must not overwrite an acceptance")
}

// TestFirstDailyConsensusSupportSurvivesMidnight pins the deliberate asymmetry:
// model support has no calendar semantics, so it must not be re-derived (which
// reloads every label set) at the start of the dawn chorus.
func TestFirstDailyConsensusSupportSurvivesMidnight(t *testing.T) {
	t.Parallel()

	var c firstDailyConsensus
	key := firstDailySupportKey([]string{birdNETModel}, consensusSpecies)
	c.storeSupport(key, true)
	c.markAccepted("2026-06-11", consensusSpecies)
	c.markAccepted("2026-06-12", consensusSpecies) // rolls the day

	shared, cached := c.lookupSupport(key)
	assert.True(t, cached)
	assert.True(t, shared)
}

// TestFirstDailySupportTTLExpires pins the bound on stale model-support verdicts:
// a model reload or variant swap can replace a model's label set while keeping
// its registry ID, which the cache key cannot see, so an entry must not be
// trusted forever.
func TestFirstDailySupportTTLExpires(t *testing.T) {
	t.Parallel()

	key := firstDailySupportKey([]string{birdNETModel}, consensusSpecies)
	c := firstDailyConsensus{
		support: map[string]supportEntry{key: {shared: true, expiresAt: time.Now().Add(-time.Second)}},
	}

	_, cached := c.lookupSupport(key)
	assert.False(t, cached, "an expired entry must not be served")
}

func TestFirstDailySupportKeyIsModelSetSensitive(t *testing.T) {
	t.Parallel()

	one := firstDailySupportKey([]string{birdNETModel}, consensusSpecies)
	two := firstDailySupportKey([]string{birdNETModel, classifier.RegistryIDPerchV2}, consensusSpecies)

	assert.NotEqual(t, one, two, "changing the active model set must re-derive the verdict")
}

// TestDynamicThresholdKeyMatchesParseAndValidateSpecies pins the shared key
// derivation: the map is written under this key, so a divergence here would make
// the dynamic-threshold exception silently never fire.
func TestDynamicThresholdKeyMatchesParseAndValidateSpecies(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "great tit", dynamicThresholdKey(consensusCommon, consensusSpecies))
	assert.Equal(t, "parus major", dynamicThresholdKey("", consensusSpecies), "falls back to the scientific name")
	assert.Empty(t, dynamicThresholdKey("", ""))
}

// TestShouldDiscardFirstDailyDetection_NilOrchestrator is a permanent regression
// test for a nil p.Bn (a zero-value Processor, or any path reached before the
// orchestrator is wired). classifier.Orchestrator.SpeciesSharedByBirdModels
// guards a nil receiver before touching any field, so this must fail open rather
// than panic.
func TestShouldDiscardFirstDailyDetection_NilOrchestrator(t *testing.T) {
	t.Parallel()

	// No seeded support memo either, so speciesSharedByActiveBirdModels has to ask
	// the nil orchestrator.
	p := &Processor{} // p.Bn is nil
	markMemo(p, false)
	item := newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8})

	discard, _ := p.shouldDiscardFirstDailyDetection(item, newConsensusSettings())
	assert.False(t, discard, "an unevaluable orchestrator must fail open")
}

// TestFirstDailyConsensusRechecksEligibilityAgainstStaleMemo pins the ordering
// between the memo and the eligibility checks. A species that was shared by
// every active bird model when the warm pass recorded "not accepted yet" can
// stop being shared if models are reconfigured mid-day. Reading that memo before
// re-checking eligibility would keep discarding the species for the rest of the
// day on the strength of an answer whose premise no longer holds.
func TestFirstDailyConsensusRechecksEligibilityAgainstStaleMemo(t *testing.T) {
	t.Parallel()

	p := &Processor{}
	markMemo(p, false)
	markSpeciesShared(p, false) // the reconfiguration

	discard, _ := p.shouldDiscardFirstDailyDetection(
		newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8}), newConsensusSettings())

	assert.False(t, discard, "a species no longer shared must be exempt despite the memo")
}

// TestWarmFirstDailyAcceptance is the two-phase flow: the warm pass resolves the
// memo from the datastore off the lock, and the gate then decides from memory
// alone. The mock's Once() proves the later gate call issues no second query.
func TestWarmFirstDailyAcceptance(t *testing.T) {
	settings := newConsensusSettings()
	p := &Processor{
		Repo:              expectSpeciesCount(t, &dbResult{count: 0}),
		pendingDetections: pendingDue(newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8})),
	}
	markSpeciesShared(p, true)

	p.warmFirstDailyAcceptance(firstDailyAt, settings)
	require.Eventually(t, func() bool { return len(p.firstDaily.lookups) == 1 }, time.Second, time.Millisecond)
	_, settled := p.firstDaily.acceptedToday(consensusDay, consensusSpecies)
	assert.False(t, settled, "a background result is applied only by a later warm pass")
	p.warmFirstDailyAcceptance(firstDailyAt, settings)

	discard, reason := p.shouldDiscardFirstDailyDetection(
		newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.7}), settings)

	assert.True(t, discard)
	assert.Equal(t, reasonFirstDailyConsensus, reason)
}

// TestWarmFirstDailyAcceptance_AcceptedSpecies covers the other datastore answer:
// a species already logged today settles the memo as accepted, so the gate lets
// the detection through.
func TestWarmFirstDailyAcceptance_AcceptedSpecies(t *testing.T) {
	settings := newConsensusSettings()
	p := &Processor{
		Repo:              expectSpeciesCount(t, &dbResult{count: 3}),
		pendingDetections: pendingDue(newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8})),
	}
	markSpeciesShared(p, true)

	p.warmFirstDailyAcceptance(firstDailyAt, settings)
	require.Eventually(t, func() bool {
		p.warmFirstDailyAcceptance(firstDailyAt, settings)
		accepted, settled := p.firstDaily.acceptedToday(consensusDay, consensusSpecies)
		return settled && accepted
	}, time.Second, time.Millisecond)

	discard, _ := p.shouldDiscardFirstDailyDetection(
		newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8}), settings)

	assert.False(t, discard)
}

// TestWarmFirstDailyAcceptance_DatastoreErrorFailsOpen pins the failure mode: an
// error leaves the memo unresolved, and the gate accepts rather than retrying the
// query under flushPendingDetections's exclusive lock.
func TestWarmFirstDailyAcceptance_DatastoreErrorFailsOpen(t *testing.T) {
	settings := newConsensusSettings()
	p := &Processor{
		Repo:              expectSpeciesCount(t, &dbResult{err: errors.NewStd("database is locked")}),
		pendingDetections: pendingDue(newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8})),
	}
	markSpeciesShared(p, true)

	p.warmFirstDailyAcceptance(firstDailyAt, settings)
	require.Eventually(t, func() bool {
		p.firstDaily.mu.Lock()
		defer p.firstDaily.mu.Unlock()
		return len(p.firstDaily.inFlight) == 0 || len(p.firstDaily.lookups) > 0
	}, time.Second, time.Millisecond)
	p.pendingDetections = nil
	p.warmFirstDailyAcceptance(firstDailyAt, settings)

	discard, _ := p.shouldDiscardFirstDailyDetection(
		newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8}), settings)

	assert.False(t, discard, "an unanswerable query must not discard")
}

// TestWarmFirstDailyAcceptance_SkipsWhenDisabled pins the opt-in boundary: on the
// default config the pass must return before locking or querying anything. The
// mock has no expectation set, so any query fails the test.
func TestWarmFirstDailyAcceptance_SkipsWhenDisabled(t *testing.T) {
	t.Parallel()

	settings := &conf.Settings{}
	settings.BirdNET.Threshold = 0.5

	p := &Processor{
		Repo:              mocks.NewMockDetectionRepository(t),
		pendingDetections: pendingDue(newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8})),
	}
	markSpeciesShared(p, true)

	p.warmFirstDailyAcceptance(firstDailyAt, settings)

	discard, _ := p.shouldDiscardFirstDailyDetection(
		newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8}), settings)

	assert.False(t, discard, "the rule must be inert until enabled")
}

func TestWarmFirstDailyAcceptance_StartsBeforeDeadline(t *testing.T) {
	item := newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8})
	item.FlushDeadline = time.Now().Add(time.Minute)

	p := &Processor{
		Repo: expectSpeciesCount(t, &dbResult{count: 0}),
		pendingDetections: map[string]PendingDetection{
			pendingKeyForDetection(consensusSource, &item.Detection): *item,
		},
	}
	markSpeciesShared(p, true)

	p.warmFirstDailyAcceptance(firstDailyAt, newConsensusSettings())
	require.Eventually(t, func() bool { return len(p.firstDaily.lookups) == 1 }, time.Second, time.Millisecond)
}

func TestWarmFirstDailyAcceptance_DedupesInFlightAndDoesNotBlock(t *testing.T) {
	settings := newConsensusSettings()
	release := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	ds := mocks.NewMockDetectionRepository(t)
	ds.EXPECT().GetBySpecies(mock.Anything, consensusSpecies, consensusDay, "", 0, 1, 0).
		Run(func(context.Context, string, string, string, int, int, int) {
			once.Do(func() { close(started) })
			<-release
		}).
		Return(nil, int64(0), nil).Once()
	p := &Processor{Repo: ds, pendingDetections: pendingDue(newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8}))}
	markSpeciesShared(p, true)

	done := make(chan struct{})
	go func() { p.warmFirstDailyAcceptance(firstDailyAt, settings); close(done) }()
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		close(release)
		t.Fatal("warm pass blocked on datastore lookup")
	}
	<-started
	p.warmFirstDailyAcceptance(firstDailyAt, settings)
	time.Sleep(20 * time.Millisecond)
	ds.AssertNumberOfCalls(t, "GetBySpecies", 1)
	close(release)
}

func TestWarmFirstDailyAcceptance_DropsStaleGeneration(t *testing.T) {
	settings := newConsensusSettings()
	release := make(chan struct{})
	started := make(chan struct{})
	ds := mocks.NewMockDetectionRepository(t)
	ds.EXPECT().GetBySpecies(mock.Anything, consensusSpecies, consensusDay, "", 0, 1, 0).
		Run(func(context.Context, string, string, string, int, int, int) { close(started); <-release }).Return(nil, int64(2), nil).Once()
	ds.EXPECT().GetBySpecies(mock.Anything, consensusSpecies, consensusDay, "", 0, 1, 0).Return(nil, int64(0), nil).Once()
	p := &Processor{Repo: ds, pendingDetections: pendingDue(newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8}))}
	markSpeciesShared(p, true)

	p.warmFirstDailyAcceptance(firstDailyAt, settings)
	<-started
	settings.Realtime.FirstDailyConsensus.Enabled = false
	settings.Realtime.FirstDailyConsensus.BatEnabled = false
	p.warmFirstDailyAcceptance(firstDailyAt, settings)
	settings.Realtime.FirstDailyConsensus.Enabled = true
	close(release)

	require.Eventually(t, func() bool {
		p.warmFirstDailyAcceptance(firstDailyAt, settings)
		accepted, settled := p.firstDaily.acceptedToday(consensusDay, consensusSpecies)
		return settled && !accepted
	}, time.Second, time.Millisecond)
}

func TestWarmFirstDailyAcceptance_PanicClearsInFlight(t *testing.T) {
	ds := mocks.NewMockDetectionRepository(t)
	ds.EXPECT().GetBySpecies(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Panic("boom").Once()
	p := &Processor{Repo: ds, pendingDetections: pendingDue(newConsensusDetection(birdNETModel, "", map[string]float64{birdNETModel: 0.8}))}
	markSpeciesShared(p, true)
	p.warmFirstDailyAcceptance(firstDailyAt, newConsensusSettings())
	require.Eventually(t, func() bool {
		p.firstDaily.applyCompletedLookups()
		p.firstDaily.mu.Lock()
		defer p.firstDaily.mu.Unlock()
		return len(p.firstDaily.inFlight) == 0
	}, time.Second, time.Millisecond)
}

// TestWarmFirstDailyAcceptance_SkipsIneligibleDetections verifies the pass shares
// the gate's own eligibility checks, so it never queries for a species this rule
// would never gate anyway. The mock has no expectation set.
func TestWarmFirstDailyAcceptance_SkipsIneligibleDetections(t *testing.T) {
	t.Parallel()

	p := &Processor{
		Repo:              mocks.NewMockDetectionRepository(t),
		pendingDetections: pendingDue(newConsensusDetection(classifier.RegistryIDBat, "", map[string]float64{classifier.RegistryIDBat: 0.8})),
	}

	p.warmFirstDailyAcceptance(firstDailyAt, newConsensusSettings())
}

func TestFirstDailyConsensusFamilySettings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name                        string
		birdEnabled, batEnabled     bool
		birdWhitelist, batWhitelist []string
		birdGated, batGated         bool
	}{
		{name: "both default off"},
		{name: "birds only", birdEnabled: true, birdGated: true},
		{name: "bats only", batEnabled: true, batGated: true},
		{name: "bird whitelist only exempts birds", birdEnabled: true, batEnabled: true, birdWhitelist: []string{consensusSpecies}, batGated: true},
		{name: "bat whitelist only exempts bats", birdEnabled: true, batEnabled: true, batWhitelist: []string{consensusSpecies}, birdGated: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			settings := newConsensusSettings()
			settings.Realtime.FirstDailyConsensus = conf.FirstDailyConsensusSettings{
				Enabled: tt.birdEnabled, BatEnabled: tt.batEnabled,
				Whitelist: tt.birdWhitelist, BatWhitelist: tt.batWhitelist,
			}
			p := &Processor{}
			markSpeciesShared(p, true)
			markSpeciesSharedBat(p, true)
			markMemo(p, false)
			for _, family := range []struct {
				model string
				gated bool
			}{
				{birdNETModel, tt.birdGated}, {classifier.RegistryIDBat, tt.batGated},
			} {
				discard, _ := p.shouldDiscardFirstDailyDetection(newConsensusDetection(family.model, "", map[string]float64{family.model: 0.8}), settings)
				assert.Equal(t, family.gated, discard, family.model)
			}
		})
	}
}

func TestWarmFirstDailyAcceptanceEnabledFamilies(t *testing.T) {
	t.Parallel()
	for _, enabledModel := range []string{birdNETModel, classifier.RegistryIDBat} {
		t.Run(enabledModel, func(t *testing.T) {
			t.Parallel()
			for _, model := range []string{birdNETModel, classifier.RegistryIDBat} {
				t.Run(model, func(t *testing.T) {
					t.Parallel()
					settings := newConsensusSettings()
					settings.Realtime.FirstDailyConsensus.Enabled = enabledModel == birdNETModel
					settings.Realtime.FirstDailyConsensus.BatEnabled = enabledModel == classifier.RegistryIDBat
					ds := mocks.NewMockDetectionRepository(t)
					if model == enabledModel {
						ds.EXPECT().GetBySpecies(mock.Anything, consensusSpecies, consensusDay, "", 0, 1, 0).Return(nil, int64(0), nil).Once()
					}
					p := &Processor{Repo: ds, pendingDetections: pendingDue(newConsensusDetection(model, "", map[string]float64{model: 0.8}))}
					markSpeciesShared(p, true)
					markSpeciesSharedBat(p, true)
					markMemo(p, false)
					generation := p.firstDaily.generation
					// One family remaining enabled must retain the memo and generation.
					p.warmFirstDailyAcceptance(firstDailyAt, settings)
					_, settled := p.firstDaily.acceptedToday(consensusDay, consensusSpecies)
					assert.True(t, settled)
					assert.Equal(t, generation, p.firstDaily.generation)
					p.firstDaily.checked = nil
					p.warmFirstDailyAcceptance(firstDailyAt, settings)
					if model == enabledModel {
						require.Eventually(t, func() bool { return len(p.firstDaily.lookups) == 1 }, time.Second, time.Millisecond)
						p.firstDaily.applyCompletedLookups()
					} else {
						assert.Empty(t, p.firstDaily.inFlight)
					}
				})
			}
		})
	}
}
