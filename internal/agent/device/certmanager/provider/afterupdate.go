package provider

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"

	api "github.com/flightctl/flightctl/api/core/v1beta1"
	"github.com/flightctl/flightctl/internal/agent/device/hook"
	"github.com/flightctl/flightctl/pkg/certmanager"
	"sigs.k8s.io/yaml"
)

// WithAfterUpdateActions wraps a storage factory so that the actions in a
// certificate's afterUpdate list run after a newly provisioned certificate has
// been stored, for example to restart a service that uses the certificate.
// The actions use the lifecycle hook action format and run like hook actions:
// path conditions match the certificate and key files of filesystem storage,
// which count as created for the first certificate and as updated afterwards.
func WithAfterUpdateActions(hookManager hook.Manager, f certmanager.StorageFactory) certmanager.StorageFactory {
	if hookManager == nil || f == nil {
		return f
	}
	return &afterUpdateStorageFactory{next: f, hookManager: hookManager}
}

type afterUpdateStorageFactory struct {
	next        certmanager.StorageFactory
	hookManager hook.Manager
}

func (f *afterUpdateStorageFactory) Type() string {
	return f.next.Type()
}

// Validate validates the wrapped storage only. Invalid afterUpdate actions are
// reported when the storage is created instead, so that they cannot stop the
// certificate from being provisioned or renewed.
func (f *afterUpdateStorageFactory) Validate(log certmanager.Logger, cc certmanager.CertificateConfig) error {
	return f.next.Validate(log, cc)
}

func (f *afterUpdateStorageFactory) New(log certmanager.Logger, cc certmanager.CertificateConfig) (certmanager.StorageProvider, error) {
	storage, err := f.next.New(log, cc)
	if err != nil {
		return nil, err
	}
	actions, err := parseAfterUpdateActions(cc)
	if err != nil {
		log.Errorf("Ignoring the afterUpdate actions of certificate %q: %v", cc.Name, err)
		return storage, nil
	}
	if len(actions) == 0 {
		return storage, nil
	}
	return &afterUpdateStorage{
		next:        storage,
		hookManager: f.hookManager,
		label:       fmt.Sprintf("certificate %q afterUpdate", cc.Name),
		actions:     actions,
		files:       storedFiles(cc),
		log:         log,
	}, nil
}

type afterUpdateStorage struct {
	next        certmanager.StorageProvider
	hookManager hook.Manager
	label       string
	actions     []api.HookAction
	files       []string
	log         certmanager.Logger
}

func (s *afterUpdateStorage) LoadCertificate(ctx context.Context) (*x509.Certificate, error) {
	return s.next.LoadCertificate(ctx)
}

// Store persists the certificate, then runs the afterUpdate actions. A failing
// action is logged but does not fail Store: the new certificate is already in
// place, and failing would make the certificate manager provision it again.
func (s *afterUpdateStorage) Store(ctx context.Context, req certmanager.StoreRequest) error {
	// A certificate that can't be loaded yet is reported as created.
	previous, _ := s.next.LoadCertificate(ctx)
	if err := s.next.Store(ctx, req); err != nil {
		return err
	}

	var created, updated []string
	if previous != nil {
		updated = s.files
	} else {
		created = s.files
	}
	if err := s.hookManager.RunActions(ctx, s.label, s.actions, created, updated); err != nil {
		s.log.Errorf("Running %s actions: %v", s.label, err)
	}
	return nil
}

// parseAfterUpdateActions decodes and validates a certificate's afterUpdate actions.
func parseAfterUpdateActions(cc certmanager.CertificateConfig) ([]api.HookAction, error) {
	if len(cc.AfterUpdate) == 0 {
		return nil, nil
	}
	var actions []api.HookAction
	if err := yaml.UnmarshalStrict(cc.AfterUpdate, &actions); err != nil {
		return nil, fmt.Errorf("parsing afterUpdate: %w", err)
	}
	var errs []error
	for i, action := range actions {
		errs = append(errs, action.Validate(fmt.Sprintf("afterUpdate[%d]", i))...)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return actions, nil
}

// storedFiles returns the files a filesystem storage writes for the certificate.
func storedFiles(cc certmanager.CertificateConfig) []string {
	if cc.Storage.Type != StorageTypeFilesystem {
		return nil
	}
	var fsConfig FileSystemStorageConfig
	if err := json.Unmarshal(cc.Storage.Config, &fsConfig); err != nil {
		return nil
	}
	var files []string
	for _, f := range []string{fsConfig.CertPath, fsConfig.KeyPath} {
		if f != "" {
			files = append(files, f)
		}
	}
	return files
}
