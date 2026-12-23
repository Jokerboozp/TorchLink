package httpapi

import (
	"context"

	"strings"

	"iot-platform/internal/model"
	"iot-platform/internal/parser"
)

// Products can be created before any devices or access instances exist.
// Resolve only immutable, published releases; uploaded drafts remain unusable.
func (s *Server) productProtocol(ctx context.Context, tenant, id string) (model.ProtocolPackage, error) {
	if id == parser.StandardProtocolID+"@1.0.0" {
		if err := s.onboarding.EnsureStandardRelease(ctx, tenant); err != nil {
			return model.ProtocolPackage{}, err
		}
	}
	key, version, ok := strings.Cut(id, "@")
	if !ok {
		return model.ProtocolPackage{}, model.ErrNotFound
	}
	release, err := s.engine.Repo.GetProtocolRelease(ctx, tenant, key, version)
	if err != nil {
		return model.ProtocolPackage{}, err
	}
	if release.Status != "PUBLISHED" || !(release.ParserType == parser.GoProtocolParserName || release.ParserType == parser.StandardParserName && id == parser.StandardProtocolID+"@1.0.0") {
		return model.ProtocolPackage{}, model.ErrNotFound
	}
	return legacyProtocolShim(release), nil
}
