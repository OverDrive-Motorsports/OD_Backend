/**
##
## OverDrive 2026
## All Technical rights reserved
##
## bootstrap.go - Builds gateway runtime dependencies and HTTP handler wiring.
##
*/

// Package app wires gateway dependencies into a runnable runtime.

package app

import (
	"net/http"
	httpinbound "overdrive/gateway/internal/adapters/inbound/http"
	"overdrive/gateway/internal/adapters/outbound/auth"
	"overdrive/gateway/internal/config"
	"overdrive/gateway/internal/core/usecases"
)

type Runtime struct {
	Handler http.Handler
	Close   func() error
}

func Build(cfg config.Config) (Runtime, error) {
	tokenValidator := auth.NewStaticTokenValidator(cfg.AuthToken)
	healthUseCase := usecases.NewCheckHealthUseCase()
	userTokenValidator, err := auth.NewUserTokenValidator(cfg.UserJWTPublicKey)
	if err != nil {
		return Runtime{}, err
	}
	userAuthorizeUseCase := usecases.NewAuthorizeUserRequestUseCase(userTokenValidator)
	adminAuthorizeUseCase := usecases.NewAuthorizeAdminRequestUseCase(tokenValidator, userTokenValidator)

	handler, err := httpinbound.NewHandler(
		cfg.Routes,
		cfg.ServiceHealthRoutes,
		cfg.RateLimitRPS,
		cfg.RateLimitBurst,
		cfg.TrustedProxies,
		healthUseCase,
		userAuthorizeUseCase,
		adminAuthorizeUseCase,
	)
	if err != nil {
		return Runtime{}, err
	}

	return Runtime{Handler: handler, Close: func() error { return nil }}, nil
}
