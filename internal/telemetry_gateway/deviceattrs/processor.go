package deviceattrs

import (
	"context"
	"errors"
	"fmt"

	"github.com/flightctl/flightctl/internal/telemetry_gateway/deviceauth"
	"github.com/google/uuid"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

type deviceattrs struct{}

var (
	// Signals the processor refuses to process unauthenticated data.
	ErrUnauthenticated = errors.New("device unauthenticated")
)

// deviceIdentity returns the device and organization IDs that the device
// authenticator stored in the request context.
func deviceIdentity(ctx context.Context) (devID, orgID string, err error) {
	if v := ctx.Value(deviceauth.DeviceIDKey); v != nil {
		if s, ok := v.(string); ok && s != "" {
			devID = s
		}
	}

	if devID == "" {
		return "", "", consumererror.NewPermanent(fmt.Errorf("%w: missing device_id in context", ErrUnauthenticated))
	}

	if v := ctx.Value(deviceauth.DeviceOrgIDKey); v != nil {
		switch t := v.(type) {
		case uuid.UUID:
			orgID = t.String()
		case string:
			orgID = t
		}
	}

	if orgID == "" {
		return "", "", consumererror.NewPermanent(fmt.Errorf("%w: missing org_id in context", ErrUnauthenticated))
	}

	return devID, orgID, nil
}

func (p *deviceattrs) processMetrics(ctx context.Context, md pmetric.Metrics) (pmetric.Metrics, error) {
	devID, orgID, err := deviceIdentity(ctx)
	if err != nil {
		return pmetric.NewMetrics(), err
	}

	rms := md.ResourceMetrics()
	for i := 0; i < rms.Len(); i++ {
		rm := rms.At(i)
		ra := rm.Resource().Attributes()
		ra.PutStr("device_id", devID)
		ra.PutStr("org_id", orgID)

		sms := rm.ScopeMetrics()
		for j := 0; j < sms.Len(); j++ {
			ms := sms.At(j).Metrics()
			for k := 0; k < ms.Len(); k++ {
				m := ms.At(k)
				switch m.Type() {
				case pmetric.MetricTypeGauge:
					dps := m.Gauge().DataPoints()
					for n := 0; n < dps.Len(); n++ {
						dp := dps.At(n)
						dp.Attributes().PutStr("device_id", devID)
						dp.Attributes().PutStr("org_id", orgID)
					}
				case pmetric.MetricTypeSum:
					dps := m.Sum().DataPoints()
					for n := 0; n < dps.Len(); n++ {
						dp := dps.At(n)
						dp.Attributes().PutStr("device_id", devID)
						dp.Attributes().PutStr("org_id", orgID)
					}
				case pmetric.MetricTypeHistogram:
					dps := m.Histogram().DataPoints()
					for n := 0; n < dps.Len(); n++ {
						dp := dps.At(n)
						dp.Attributes().PutStr("device_id", devID)
						dp.Attributes().PutStr("org_id", orgID)
					}
				case pmetric.MetricTypeExponentialHistogram:
					dps := m.ExponentialHistogram().DataPoints()
					for n := 0; n < dps.Len(); n++ {
						dp := dps.At(n)
						dp.Attributes().PutStr("device_id", devID)
						dp.Attributes().PutStr("org_id", orgID)
					}
				case pmetric.MetricTypeSummary:
					dps := m.Summary().DataPoints()
					for n := 0; n < dps.Len(); n++ {
						dp := dps.At(n)
						dp.Attributes().PutStr("device_id", devID)
						dp.Attributes().PutStr("org_id", orgID)
					}
				}
			}
		}
	}
	return md, nil
}

func (p *deviceattrs) processLogs(ctx context.Context, ld plog.Logs) (plog.Logs, error) {
	devID, orgID, err := deviceIdentity(ctx)
	if err != nil {
		return plog.NewLogs(), err
	}

	rls := ld.ResourceLogs()
	for i := 0; i < rls.Len(); i++ {
		ra := rls.At(i).Resource().Attributes()
		ra.PutStr("device_id", devID)
		ra.PutStr("org_id", orgID)
	}
	return ld, nil
}

func (p *deviceattrs) processTraces(ctx context.Context, td ptrace.Traces) (ptrace.Traces, error) {
	devID, orgID, err := deviceIdentity(ctx)
	if err != nil {
		return ptrace.NewTraces(), err
	}

	rss := td.ResourceSpans()
	for i := 0; i < rss.Len(); i++ {
		ra := rss.At(i).Resource().Attributes()
		ra.PutStr("device_id", devID)
		ra.PutStr("org_id", orgID)
	}
	return td, nil
}
