package freightstore

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	cloudevents "github.com/cloudevents/sdk-go/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/event"
	"github.com/akuity/kargo/pkg/server/user"
)

type recordingSender struct {
	events []cloudevents.Event
}

func (s *recordingSender) Send(_ context.Context, evt cloudevents.Event) error {
	s.events = append(s.events, evt)
	return nil
}

func (s *recordingSender) Shutdown() {}

func (s *recordingSender) types() []string {
	types := make([]string, len(s.events))
	for i, evt := range s.events {
		types[i] = evt.Type()
	}
	return types
}

func TestListFreightFromOriginRejectsBadOptions(t *testing.T) {
	t.Parallel()
	// Options are checked before the database is used, so the Store needs
	// none.
	c := &store{}
	origin := kargoapi.FreightOrigin{
		Kind: kargoapi.FreightOriginKindWarehouse,
		Name: "fake-warehouse",
	}
	testCases := []struct {
		name    string
		origin  kargoapi.FreightOrigin
		opts    *freightclient.ListFreightFromOriginOptions
		wantErr string
	}{
		{
			name:    "unsupported origin kind",
			origin:  kargoapi.FreightOrigin{Kind: "Bogus", Name: "fake-warehouse"},
			wantErr: `unsupported origin kind "Bogus"`,
		},
		{
			name:   "unsupported availability strategy",
			origin: origin,
			opts: &freightclient.ListFreightFromOriginOptions{
				VerifiedIn:           []string{"up-a"},
				AvailabilityStrategy: "Bogus",
			},
			// The API server answers 400 by matching this text.
			wantErr: "unsupported AvailabilityStrategy",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			_, err := c.ListFreightFromOrigin(
				context.Background(),
				"fake-project",
				testCase.origin,
				testCase.opts,
			)
			require.ErrorContains(t, err, testCase.wantErr)
		})
	}
}

func TestMatchesListOptions(t *testing.T) {
	t.Parallel()
	now := &metav1.Time{}
	freight := &kargoapi.Freight{
		Status: kargoapi.FreightStatus{
			CurrentlyIn: map[string]kargoapi.CurrentStage{"dev": {Since: now}},
			VerifiedIn: map[string]kargoapi.VerifiedStage{
				"dev": {VerifiedAt: now},
				"qa":  {VerifiedAt: now},
			},
			ApprovedFor: map[string]kargoapi.ApprovedStage{"prod": {ApprovedAt: now}},
		},
	}
	testCases := []struct {
		name string
		opts freightclient.ListFreightFromOriginOptions
		want bool
	}{
		{
			name: "no options selects everything",
			want: true,
		},
		{
			name: "currently in another Stage",
			opts: freightclient.ListFreightFromOriginOptions{CurrentlyIn: "qa"},
			want: false,
		},
		{
			name: "currently in the Stage",
			opts: freightclient.ListFreightFromOriginOptions{CurrentlyIn: "dev"},
			want: true,
		},
		{
			name: "approved for the Stage",
			opts: freightclient.ListFreightFromOriginOptions{ApprovedFor: "prod"},
			want: true,
		},
		{
			name: "not approved for the Stage",
			opts: freightclient.ListFreightFromOriginOptions{ApprovedFor: "uat"},
			want: false,
		},
		{
			name: "approved but not currently in the Stage",
			opts: freightclient.ListFreightFromOriginOptions{
				ApprovedFor: "prod",
				CurrentlyIn: "qa",
			},
			want: false,
		},
		{
			name: "verified in one of the Stages",
			opts: freightclient.ListFreightFromOriginOptions{
				VerifiedIn:           []string{"uat", "qa"},
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyOneOf,
			},
			want: true,
		},
		{
			name: "verified in one of the Stages defaults to all of them",
			opts: freightclient.ListFreightFromOriginOptions{VerifiedIn: []string{"uat", "qa"}},
			want: false,
		},
		{
			name: "verified in none of the Stages",
			opts: freightclient.ListFreightFromOriginOptions{VerifiedIn: []string{"uat"}},
			want: false,
		},
		{
			name: "verified in all of the Stages",
			opts: freightclient.ListFreightFromOriginOptions{
				VerifiedIn:           []string{"dev", "qa"},
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyAll,
			},
			want: true,
		},
		{
			name: "not verified in all of the Stages",
			opts: freightclient.ListFreightFromOriginOptions{
				VerifiedIn:           []string{"dev", "uat"},
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyAll,
			},
			want: false,
		},
		{
			name: "approval stands in for verification",
			opts: freightclient.ListFreightFromOriginOptions{
				ApprovedFor: "prod",
				VerifiedIn:  []string{"uat"},
			},
			want: true,
		},
		{
			name: "all of no Stages does not stand in for approval",
			opts: freightclient.ListFreightFromOriginOptions{
				ApprovedFor:          "uat",
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyAll,
			},
			want: false,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			strategy := testCase.opts.AvailabilityStrategy.OrDefault()
			require.Equal(t, testCase.want, matchesListOptions(freight, &testCase.opts, strategy))
		})
	}
}

func TestFilterFreightForOrigin(t *testing.T) {
	t.Parallel()
	now := metav1.Now()
	newFreight := func(name string, status kargoapi.FreightStatus) kargoapi.Freight {
		return kargoapi.Freight{
			ObjectMeta: metav1.ObjectMeta{Namespace: "fake-project", Name: name},
			Status:     status,
		}
	}
	// The Freight of one origin, as the API server's tests of the Kubernetes
	// implementation had it. Listed out of name order on purpose.
	all := []kargoapi.Freight{
		newFreight("verified-ab", kargoapi.FreightStatus{
			VerifiedIn: map[string]kargoapi.VerifiedStage{"up-a": {}, "up-b": {}},
		}),
		newFreight("plain", kargoapi.FreightStatus{}),
		newFreight("approved", kargoapi.FreightStatus{
			ApprovedFor: map[string]kargoapi.ApprovedStage{"downstream": {}},
		}),
		newFreight("verified-a", kargoapi.FreightStatus{
			VerifiedIn: map[string]kargoapi.VerifiedStage{"up-a": {}},
		}),
		// Verified, and current since moments ago: it has not soaked.
		newFreight("current-a", kargoapi.FreightStatus{
			VerifiedIn:  map[string]kargoapi.VerifiedStage{"up-a": {}},
			CurrentlyIn: map[string]kargoapi.CurrentStage{"up-a": {Since: &now}},
		}),
		newFreight("soaked-a", kargoapi.FreightStatus{
			VerifiedIn: map[string]kargoapi.VerifiedStage{
				"up-a": {LongestCompletedSoak: &metav1.Duration{Duration: 2 * time.Hour}},
			},
		}),
	}
	testCases := []struct {
		name string
		opts freightclient.ListFreightFromOriginOptions
		want []string
	}{
		{
			name: "no options selects all, in name order",
			want: []string{"approved", "current-a", "plain", "soaked-a", "verified-a", "verified-ab"},
		},
		{
			name: "approvedFor",
			opts: freightclient.ListFreightFromOriginOptions{ApprovedFor: "downstream"},
			want: []string{"approved"},
		},
		{
			name: "approvedFor is OR'ed with verifiedIn",
			opts: freightclient.ListFreightFromOriginOptions{
				ApprovedFor: "downstream",
				VerifiedIn:  []string{"up-b"},
			},
			want: []string{"approved", "verified-ab"},
		},
		{
			name: "repeated verifiedIn defaults to All",
			opts: freightclient.ListFreightFromOriginOptions{VerifiedIn: []string{"up-a", "up-b"}},
			want: []string{"verified-ab"},
		},
		{
			name: "repeated verifiedIn with the OneOf availabilityStrategy",
			opts: freightclient.ListFreightFromOriginOptions{
				VerifiedIn:           []string{"up-a", "up-b"},
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyOneOf,
			},
			want: []string{"current-a", "soaked-a", "verified-a", "verified-ab"},
		},
		{
			name: "repeated verifiedIn with the All availabilityStrategy",
			opts: freightclient.ListFreightFromOriginOptions{
				VerifiedIn:           []string{"up-a", "up-b"},
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyAll,
			},
			want: []string{"verified-ab"},
		},
		{
			name: "currentlyIn",
			opts: freightclient.ListFreightFromOriginOptions{
				VerifiedIn:  []string{"up-a"},
				CurrentlyIn: "up-a",
			},
			want: []string{"current-a"},
		},
		{
			name: "requiredSoakTime",
			opts: freightclient.ListFreightFromOriginOptions{
				VerifiedIn:       []string{"up-a"},
				RequiredSoakTime: &metav1.Duration{Duration: time.Hour},
			},
			want: []string{"soaked-a"},
		},
		{
			name: "approval bypasses requiredSoakTime",
			opts: freightclient.ListFreightFromOriginOptions{
				ApprovedFor:      "downstream",
				VerifiedIn:       []string{"up-a"},
				RequiredSoakTime: &metav1.Duration{Duration: time.Hour},
			},
			want: []string{"approved", "soaked-a"},
		},
		{
			name: "requiredSoakTime in all of the Stages",
			opts: freightclient.ListFreightFromOriginOptions{
				VerifiedIn:           []string{"up-a", "up-b"},
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyAll,
				RequiredSoakTime:     &metav1.Duration{Duration: time.Hour},
			},
			want: []string{},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			strategy := testCase.opts.AvailabilityStrategy.OrDefault()
			freight := filterFreightForOrigin(all, &testCase.opts, strategy)
			names := make([]string, len(freight))
			for i, f := range freight {
				names[i] = f.Name
			}
			require.Equal(t, testCase.want, names)
		})
	}
}

func TestListFreightWatchRejectsBadToken(t *testing.T) {
	t.Parallel()
	// The token is parsed before the database is used, so the Store needs
	// none.
	_, _, err := (&store{}).ListFreightWatch(context.Background(), "fake-project", "not-a-time")
	var tokenErr *ContinueTokenError
	require.ErrorAs(t, err, &tokenErr)
	require.Equal(t, "not-a-time", tokenErr.Token)
}

func TestParseContinueToken(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 20, 10, 0, 0, 123456000, time.UTC)
	parsed, err := parseContinueToken(fmt.Sprint(at.UnixMicro()))
	require.NoError(t, err)
	require.True(t, at.Equal(*parsed))

	// "0", which legacy clients send, and no token at all stand for no time:
	// everything.
	for _, token := range []string{"0", ""} {
		parsed, err = parseContinueToken(token)
		require.NoError(t, err)
		require.True(t, parsed.IsZero(), token)
	}

	_, err = parseContinueToken("not-a-time")
	require.Error(t, err)
}

func TestConstraintViolations(t *testing.T) {
	t.Parallel()
	unique := &pgconn.PgError{Code: "23505", ConstraintName: aliasConstraint}
	foreignKey := &pgconn.PgError{Code: "23503", ConstraintName: projectConstraint}
	wrapped := fmt.Errorf("error creating Freight: %w", unique)

	require.True(t, isUniqueViolation(unique, aliasConstraint))
	require.True(t, isUniqueViolation(wrapped, aliasConstraint))
	require.False(t, isUniqueViolation(unique, nameConstraint))
	require.False(t, isUniqueViolation(foreignKey, projectConstraint))
	require.False(t, isUniqueViolation(errors.New("something went wrong"), aliasConstraint))

	require.True(t, isForeignKeyViolation(foreignKey, projectConstraint))
	require.False(t, isForeignKeyViolation(unique, aliasConstraint))
}

func TestEmitFreightCurrentlyInStage(t *testing.T) {
	t.Parallel()
	freightRow := database.FreightRow{
		ProjectName:   "fake-project",
		Name:          "fake-freight",
		ArtifactsData: "{}",
	}
	testCases := []struct {
		name            string
		identity        user.Identity
		verifiedInStage bool
		wantMessage     string
	}{
		{
			name:        "unverified, without an actor",
			wantMessage: `Freight currently in Stage "fake-stage"`,
		},
		{
			name:            "verified, by an actor",
			identity:        user.Admin{},
			verifiedInStage: true,
			wantMessage:     `Freight currently in Stage "fake-stage" by "` + user.Admin{}.Actor() + `"`,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			if testCase.identity != nil {
				ctx = user.ContextWithIdentity(ctx, testCase.identity)
			}
			sender := &recordingSender{}
			freightstore := store{eventSender: sender}
			freightstore.emitFreightCurrentlyInStage(ctx, freightRow, "fake-stage", testCase.verifiedInStage)
			require.Len(t, sender.events, 1)
			data := &event.FreightCurrentlyInStage{}
			require.NoError(t, sender.events[0].DataAs(data))
			require.Equal(t, testCase.wantMessage, data.Message)
			require.Equal(t, "fake-stage", data.StageName)
			require.Equal(t, testCase.verifiedInStage, data.VerifiedInStage)
		})
	}

	t.Run("no sender", func(t *testing.T) {
		t.Parallel()
		require.NotPanics(t, func() {
			freightstore := store{}
			freightstore.emitFreightCurrentlyInStage(context.Background(), freightRow, "fake-stage", false)
		})
	})
}

func TestEmitFreightVerifiedInStage(t *testing.T) {
	t.Parallel()
	freightRow := database.FreightRow{
		ProjectName:   "fake-project",
		Name:          "fake-freight",
		ArtifactsData: "{}",
	}
	sender := &recordingSender{}
	freightstore := store{eventSender: sender}
	freightstore.emitFreightVerifiedInStage(context.Background(), freightRow, "fake-stage")
	require.Equal(t, []string{string(kargoapi.EventTypeFreightVerifiedInStage)}, sender.types())
	data := &event.FreightVerifiedInStage{}
	require.NoError(t, sender.events[0].DataAs(data))
	require.Equal(t, `Freight verified in Stage "fake-stage"`, data.Message)
	require.Equal(t, "fake-freight", data.Name)

	require.NotPanics(t, func() {
		freightstore := store{}
		freightstore.emitFreightVerifiedInStage(context.Background(), freightRow, "fake-stage")
	})
}
