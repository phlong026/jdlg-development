package contentstorage

import "context"

// GetPrivate checks current anonymous access rather than assuming an object
// is still private because an earlier Put verified it. Only archive paths
// opt into the extra probes; existing content readers are unchanged.
func (s *COSStore) GetPrivate(ctx context.Context, scope, assetID string, max int64) ([]byte, string, error) {
	key, err := s.ObjectKey(scope, assetID)
	if err != nil {
		return nil, "", err
	}
	if err = s.provePrivate(ctx, key); err != nil {
		return nil, "", err
	}
	data, mime, err := s.Get(ctx, scope, assetID, max)
	if err != nil {
		return nil, "", err
	}
	if err = s.provePrivate(ctx, key); err != nil {
		return nil, "", err
	}
	return data, mime, nil
}

// PutPrivateArchive never deletes an ambiguously written object. Its pending
// reservation is intentionally recoverable by another authorized instance.
func (s *COSStore) PutPrivateArchive(ctx context.Context, scope, assetID string, data []byte, mime string) error {
	return s.putVerified(ctx, scope, assetID, data, mime, false)
}
