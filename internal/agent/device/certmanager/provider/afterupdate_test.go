package provider

import (
	"context"
	"crypto/x509"
	"errors"
	"testing"

	api "github.com/flightctl/flightctl/api/core/v1beta1"
	"github.com/flightctl/flightctl/internal/agent/device/hook"
	"github.com/flightctl/flightctl/pkg/certmanager"
	"github.com/flightctl/flightctl/pkg/log"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"sigs.k8s.io/yaml"
)

type fakeStorage struct {
	previous *x509.Certificate
	storeErr error
	stored   int
}

func (s *fakeStorage) Store(context.Context, certmanager.StoreRequest) error {
	s.stored++
	return s.storeErr
}

func (s *fakeStorage) LoadCertificate(context.Context) (*x509.Certificate, error) {
	if s.previous == nil {
		return nil, errors.New("reading cert file: no such file or directory")
	}
	return s.previous, nil
}

type fakeStorageFactory struct {
	storage     *fakeStorage
	validateErr error
}

func (f *fakeStorageFactory) Type() string { return "fake" }

func (f *fakeStorageFactory) New(certmanager.Logger, certmanager.CertificateConfig) (certmanager.StorageProvider, error) {
	return f.storage, nil
}

func (f *fakeStorageFactory) Validate(certmanager.Logger, certmanager.CertificateConfig) error {
	return f.validateErr
}

// certConfig parses a certs.d entry the same way the drop-in config provider does.
func certConfig(t *testing.T, afterUpdate string) certmanager.CertificateConfig {
	t.Helper()
	entry := `
name: otel
storage:
  type: filesystem
  config:
    cert-path: /etc/otelcol/certs/otel.crt
    key-path: /etc/otelcol/certs/otel.key
` + afterUpdate
	var cc certmanager.CertificateConfig
	require.NoError(t, yaml.Unmarshal([]byte(entry), &cc))
	return cc
}

const restartCollector = `
afterUpdate:
  - run: systemctl try-restart otelcol.service
    timeout: 30s
`

const invalidAfterUpdate = `
afterUpdate:
  run: systemctl try-restart otelcol.service
`

var otelFiles = []string{"/etc/otelcol/certs/otel.crt", "/etc/otelcol/certs/otel.key"}

func TestAfterUpdateValidate(t *testing.T) {
	testCases := []struct {
		name        string
		afterUpdate string
		validateErr error
		expectedErr string
	}{
		{
			name: "When afterUpdate is not set it should accept the configuration",
		},
		{
			name:        "When afterUpdate has run actions it should accept the configuration",
			afterUpdate: restartCollector,
		},
		{
			name:        "When afterUpdate is invalid it should still accept the configuration so the certificate is renewed",
			afterUpdate: invalidAfterUpdate,
		},
		{
			name:        "When the wrapped storage rejects the configuration it should return its error",
			afterUpdate: restartCollector,
			validateErr: errors.New("cert-path is required"),
			expectedErr: "cert-path is required",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require := require.New(t)
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			factory := WithAfterUpdateActions(hook.NewMockManager(ctrl), &fakeStorageFactory{validateErr: tc.validateErr})
			err := factory.Validate(log.NewPrefixLogger("test"), certConfig(t, tc.afterUpdate))
			if tc.expectedErr != "" {
				require.ErrorContains(err, tc.expectedErr)
				return
			}
			require.NoError(err)
		})
	}
}

func TestAfterUpdateStore(t *testing.T) {
	storeErr := errors.New("disk full")
	testCases := []struct {
		name        string
		afterUpdate string
		previous    *x509.Certificate
		storeErr    error
		setupMocks  func(*hook.MockManager)
		expectedErr error
	}{
		{
			name: "When afterUpdate is not set it should store without running actions",
			setupMocks: func(hookManager *hook.MockManager) {
				hookManager.EXPECT().RunActions(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			},
		},
		{
			name:        "When the first certificate is stored it should run the actions with the files as created",
			afterUpdate: restartCollector,
			setupMocks: func(hookManager *hook.MockManager) {
				hookManager.EXPECT().RunActions(gomock.Any(), `certificate "otel" afterUpdate`, gomock.Len(1), otelFiles, gomock.Nil()).
					DoAndReturn(func(_ context.Context, _ string, actions []api.HookAction, _, _ []string) error {
						run, err := actions[0].AsHookActionRun()
						if err != nil {
							return err
						}
						if run.Run != "systemctl try-restart otelcol.service" {
							return errors.New("unexpected action")
						}
						return nil
					}).Times(1)
			},
		},
		{
			name:        "When a renewed certificate is stored it should run the actions with the files as updated",
			afterUpdate: restartCollector,
			previous:    &x509.Certificate{},
			setupMocks: func(hookManager *hook.MockManager) {
				hookManager.EXPECT().RunActions(gomock.Any(), gomock.Any(), gomock.Len(1), gomock.Nil(), otelFiles).Return(nil).Times(1)
			},
		},
		{
			name:        "When storing fails it should return the error without running the actions",
			afterUpdate: restartCollector,
			storeErr:    storeErr,
			setupMocks: func(hookManager *hook.MockManager) {
				hookManager.EXPECT().RunActions(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			},
			expectedErr: storeErr,
		},
		{
			name:        "When an action fails it should still report the certificate as stored",
			afterUpdate: restartCollector,
			setupMocks: func(hookManager *hook.MockManager) {
				hookManager.EXPECT().RunActions(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(errors.New("exit code 1")).Times(1)
			},
		},
		{
			name:        "When afterUpdate is invalid it should store the certificate without running actions",
			afterUpdate: invalidAfterUpdate,
			setupMocks: func(hookManager *hook.MockManager) {
				hookManager.EXPECT().RunActions(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require := require.New(t)
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			hookManager := hook.NewMockManager(ctrl)
			tc.setupMocks(hookManager)
			storage := &fakeStorage{previous: tc.previous, storeErr: tc.storeErr}
			factory := WithAfterUpdateActions(hookManager, &fakeStorageFactory{storage: storage})

			provider, err := factory.New(log.NewPrefixLogger("test"), certConfig(t, tc.afterUpdate))
			require.NoError(err)

			err = provider.Store(context.Background(), certmanager.StoreRequest{Result: &certmanager.ProvisionResult{Ready: true}})
			if tc.expectedErr != nil {
				require.ErrorIs(err, tc.expectedErr)
			} else {
				require.NoError(err)
			}
			require.Equal(1, storage.stored)
		})
	}
}
