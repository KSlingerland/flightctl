package deviceattrs

import (
	"context"
	"testing"

	"github.com/flightctl/flightctl/internal/telemetry_gateway/deviceauth"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

// putSpoofedIdentity sets identity attributes a device might send itself.
func putSpoofedIdentity(attrs pcommon.Map) {
	attrs.PutStr("device_id", "spoofed-device")
	attrs.PutStr("org_id", "spoofed-org")
}

func TestProcessorSetsDeviceIdentity(t *testing.T) {
	orgID := uuid.New()
	authenticated := context.WithValue(context.Background(), deviceauth.DeviceIDKey, "testdevice")

	tests := []struct {
		name      string
		ctx       context.Context
		wantOrgID string
		wantErr   bool
	}{
		{
			name:      "When the device is authenticated it should overwrite device_id and org_id with the certificate identity",
			ctx:       context.WithValue(authenticated, deviceauth.DeviceOrgIDKey, orgID),
			wantOrgID: orgID.String(),
		},
		{
			name:      "When the org ID is stored as a string it should use it as org_id",
			ctx:       context.WithValue(authenticated, deviceauth.DeviceOrgIDKey, "org-from-string"),
			wantOrgID: "org-from-string",
		},
		{
			name:    "When the device ID is missing it should reject the data as unauthenticated",
			ctx:     context.WithValue(context.Background(), deviceauth.DeviceOrgIDKey, orgID),
			wantErr: true,
		},
		{
			name:    "When the org ID is missing it should reject the data as unauthenticated",
			ctx:     authenticated,
			wantErr: true,
		},
	}

	// Each signal returns the attribute maps that must carry the device identity.
	signals := []struct {
		name    string
		process func(ctx context.Context) ([]pcommon.Map, error)
	}{
		{
			name: "metrics",
			process: func(ctx context.Context) ([]pcommon.Map, error) {
				md := pmetric.NewMetrics()
				rm := md.ResourceMetrics().AppendEmpty()
				putSpoofedIdentity(rm.Resource().Attributes())
				m := rm.ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
				m.SetName("test_metric")
				dp := m.SetEmptyGauge().DataPoints().AppendEmpty()
				dp.SetDoubleValue(1)
				putSpoofedIdentity(dp.Attributes())

				got, err := (&deviceattrs{}).processMetrics(ctx, md)
				if err != nil {
					require.Zero(t, got.ResourceMetrics().Len())
					return nil, err
				}
				grm := got.ResourceMetrics().At(0)
				gdp := grm.ScopeMetrics().At(0).Metrics().At(0).Gauge().DataPoints().At(0)
				return []pcommon.Map{grm.Resource().Attributes(), gdp.Attributes()}, nil
			},
		},
		{
			name: "logs",
			process: func(ctx context.Context) ([]pcommon.Map, error) {
				ld := plog.NewLogs()
				rl := ld.ResourceLogs().AppendEmpty()
				putSpoofedIdentity(rl.Resource().Attributes())
				rl.ScopeLogs().AppendEmpty().LogRecords().AppendEmpty().Body().SetStr("test log")

				got, err := (&deviceattrs{}).processLogs(ctx, ld)
				if err != nil {
					require.Zero(t, got.ResourceLogs().Len())
					return nil, err
				}
				require.Equal(t, 1, got.LogRecordCount())
				return []pcommon.Map{got.ResourceLogs().At(0).Resource().Attributes()}, nil
			},
		},
		{
			name: "traces",
			process: func(ctx context.Context) ([]pcommon.Map, error) {
				td := ptrace.NewTraces()
				rs := td.ResourceSpans().AppendEmpty()
				putSpoofedIdentity(rs.Resource().Attributes())
				rs.ScopeSpans().AppendEmpty().Spans().AppendEmpty().SetName("test span")

				got, err := (&deviceattrs{}).processTraces(ctx, td)
				if err != nil {
					require.Zero(t, got.ResourceSpans().Len())
					return nil, err
				}
				require.Equal(t, 1, got.SpanCount())
				return []pcommon.Map{got.ResourceSpans().At(0).Resource().Attributes()}, nil
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, signal := range signals {
				t.Run(signal.name, func(t *testing.T) {
					attrMaps, err := signal.process(tt.ctx)
					if tt.wantErr {
						require.ErrorIs(t, err, ErrUnauthenticated)
						require.True(t, consumererror.IsPermanent(err), "expected a permanent error")
						return
					}
					require.NoError(t, err)
					for _, attrs := range attrMaps {
						devID, ok := attrs.Get("device_id")
						require.True(t, ok, "device_id attribute missing")
						require.Equal(t, "testdevice", devID.Str())
						orgID, ok := attrs.Get("org_id")
						require.True(t, ok, "org_id attribute missing")
						require.Equal(t, tt.wantOrgID, orgID.Str())
					}
				})
			}
		})
	}
}
