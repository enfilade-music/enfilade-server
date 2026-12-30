package factory

import (
	"encoding/json"
	"fmt"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/crypto"
	"github.com/enfilade-music/enfilade-server/internal/port"
	"github.com/enfilade-music/enfilade-server/internal/storage/local"
	"github.com/enfilade-music/enfilade-server/internal/storage/s3"
	"github.com/enfilade-music/enfilade-server/internal/storage/webdav"
)

// Open instantiates the appropriate StorageProvider for loc, decrypting
// SecretRef in memory via box when required.
func Open(loc domain.StorageLocation, box *crypto.Box) (port.StorageProvider, error) {
	switch loc.ProviderType {
	case "local":
		var cfg domain.LocalStorageConfig
		if err := json.Unmarshal([]byte(loc.ConfigJSON), &cfg); err != nil || cfg.Path == "" {
			return nil, fmt.Errorf("%w: invalid local storage config", domain.ErrValidation)
		}
		return local.New(cfg.Path)

	case "webdav":
		var cfg domain.WebDAVStorageConfig
		if err := json.Unmarshal([]byte(loc.ConfigJSON), &cfg); err != nil || cfg.BaseURL == "" {
			return nil, fmt.Errorf("%w: invalid webdav storage config", domain.ErrValidation)
		}
		password := ""
		if loc.SecretRef != "" {
			if box == nil {
				return nil, fmt.Errorf("%w: ENFILADE_MASTER_KEY required to decrypt webdav credentials", domain.ErrUnavailable)
			}
			plain, err := box.Decrypt(loc.SecretRef)
			if err != nil {
				return nil, fmt.Errorf("%w: decrypt webdav credentials: %v", domain.ErrAuthExpired, err)
			}
			password = string(plain)
		}
		return webdav.New(webdav.Config{
			BaseURL:  cfg.BaseURL,
			Username: cfg.Username,
			Password: password,
		})

	case "s3":
		var cfg domain.S3StorageConfig
		if err := json.Unmarshal([]byte(loc.ConfigJSON), &cfg); err != nil || cfg.Endpoint == "" || cfg.Bucket == "" {
			return nil, fmt.Errorf("%w: invalid s3 storage config", domain.ErrValidation)
		}
		secretKey := ""
		if loc.SecretRef != "" {
			if box == nil {
				return nil, fmt.Errorf("%w: ENFILADE_MASTER_KEY required to decrypt s3 credentials", domain.ErrUnavailable)
			}
			plain, err := box.Decrypt(loc.SecretRef)
			if err != nil {
				return nil, fmt.Errorf("%w: decrypt s3 credentials: %v", domain.ErrAuthExpired, err)
			}
			secretKey = string(plain)
		}
		return s3.New(s3.Config{
			Endpoint:  cfg.Endpoint,
			Bucket:    cfg.Bucket,
			Region:    cfg.Region,
			AccessKey: cfg.AccessKey,
			SecretKey: secretKey,
			PathStyle: cfg.PathStyle,
		})

	default:
		return nil, fmt.Errorf("%w: unsupported provider type %q", domain.ErrValidation, loc.ProviderType)
	}
}
