package service

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/service/routeplan"
)

const routeDialectOpenRouter = "openrouter"

func EvaluateRouteCompatibility(
	route routeplan.Route,
	request dto.Request,
) (routeplan.Route, error) {
	for index := range route.Candidates {
		candidate := &route.Candidates[index]
		target, ok := routeplan.RelayFormatForProtocol(candidate.TargetProtocol)
		if !ok {
			return routeplan.Route{}, fmt.Errorf(
				"auto candidate %q has unsupported target protocol %q",
				candidate.ID,
				candidate.TargetProtocol,
			)
		}
		openRouterDialect := strings.EqualFold(candidate.TargetDialect, routeDialectOpenRouter)
		preflight, err := relayconvert.PreflightRequest(&convmeta.Values{
			Options: &convmeta.Options{
				OpenRouterDialect:           openRouterDialect,
				PromptCacheOptionsSupported: openRouterDialect,
			},
		}, target, request)
		if err != nil {
			var failure *relayconvert.ConversionFailure
			if errors.As(err, &failure) && failure.Scope == relayconvert.ConversionFailureScopeRoute {
				candidate.Compatibility = routeplan.CompatibilityIncompatible
				continue
			}
			return routeplan.Route{}, fmt.Errorf(
				"preflighting auto candidate %q: %w",
				candidate.ID,
				err,
			)
		}

		lossy := preflight.Quality != relayconvert.RequestConverterQualityGood
		rejected := false
		for _, disposition := range preflight.Dispositions {
			switch disposition.Action {
			case relayconvert.RequestFieldDispositionDrop:
				lossy = true
			case relayconvert.RequestFieldDispositionReject:
				rejected = true
			}
		}
		switch {
		case rejected:
			candidate.Compatibility = routeplan.CompatibilityIncompatible
		case lossy && candidate.AllowLossy:
			candidate.Compatibility = routeplan.CompatibilityAuthorizedLossy
		case lossy:
			candidate.Compatibility = routeplan.CompatibilityIncompatible
		default:
			candidate.Compatibility = routeplan.CompatibilityLossless
		}
	}
	return route, nil
}
