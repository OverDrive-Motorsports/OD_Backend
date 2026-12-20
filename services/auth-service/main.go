/**
##
## OverDrive 2026
## All Technical rights reserved
##
## main.go - Service entrypoint and HTTP server bootstrap for auth-service.
##
*/

package main

import (
	"fmt"
	"log"
	"os"
	db "overdrive/services/auth-service/resources/db"
	httpadapter "overdrive/services/auth-service/src/adapters/http"
	mailadapter "overdrive/services/auth-service/src/adapters/mail"
	oauthadapter "overdrive/services/auth-service/src/adapters/oauth"
	prismaadapter "overdrive/services/auth-service/src/adapters/repository/prisma"
	"overdrive/services/auth-service/src/adapters/throttle"
	"overdrive/services/auth-service/src/core/usecases"
	"overdrive/shared/authjwt"
	"overdrive/shared/bootstrap"
	"time"
)

// accountAttemptPolicy limits the attempts per email (login) and per session (refresh, logout):
// 5 free, then a delay of 1s doubling per failure up to 15 minutes. A key idle for an hour is
// forgotten; a successful login forgives the account at once.
var accountAttemptPolicy = throttle.Policy{
	FreeAttempts: 5,
	BaseDelay:    time.Second,
	MaxDelay:     15 * time.Minute,
	Forget:       time.Hour,
	MaxKeys:      100_000,
}

// ipAttemptPolicy limits the failed attempts per client IP, across accounts and the three
// routes: looser than per account, since users behind one NAT share it, and successes are
// given back.
var ipAttemptPolicy = throttle.Policy{
	FreeAttempts: 30,
	BaseDelay:    time.Second,
	MaxDelay:     15 * time.Minute,
	Forget:       time.Hour,
	MaxKeys:      100_000,
}

// registrationAttemptPolicy limits the account creations (password and OAuth) per client IP,
// against automated sign-ups: 5, then a delay of 1 minute doubling per attempt up to an hour,
// until the IP has made no attempt for a day. Successful registrations count.
var registrationAttemptPolicy = throttle.Policy{
	FreeAttempts: 5,
	BaseDelay:    time.Minute,
	MaxDelay:     time.Hour,
	Forget:       24 * time.Hour,
	MaxKeys:      100_000,
}

// main serves without argument; `healthcheck` probes the running service (see bootstrap.Main),
// and `generate-jwt-key` prints a new access-token key pair. It exits non-zero on failure.
func main() {
	if len(os.Args) == 2 && os.Args[1] == "generate-jwt-key" {
		printJWTKeyPair()
		return
	}
	bootstrap.Main("auth-service", run)
}

// printJWTKeyPair prints a new Ed25519 key pair as the two env lines to copy: the private key
// stays with auth-service, the public key goes to every service verifying access tokens.
func printJWTKeyPair() {
	private, public := authjwt.GenerateKey()
	fmt.Printf("AUTH_JWT_PRIVATE_KEY=%s\nAUTH_JWT_PUBLIC_KEY=%s\n", private, public)
}

// run wires the dependencies and serves until SIGINT/SIGTERM. Returning instead of calling
// log.Fatal lets the deferred cleanup (database disconnect) run on every exit path.
func run() error {
	cfg, err := bootstrap.LoadConfig(
		"auth-service",
		"Authentication and token lifecycle service.",
	)
	if err != nil {
		return err
	}
	shutdownTimeout, err := bootstrap.ShutdownTimeout()
	if err != nil {
		return err
	}

	// Required, no fallback: only auth-service holds this key, the other services verify the
	// access tokens with its public half and so can't sign any.
	signer, err := authjwt.NewSigner(os.Getenv("AUTH_JWT_PRIVATE_KEY"))
	if err != nil {
		return fmt.Errorf("AUTH_JWT_PRIVATE_KEY: %w (generate a key pair with: go run ./services/auth-service generate-jwt-key)", err)
	}
	log.Printf("access tokens signed with key %s", authjwt.KeyID(signer.PublicKey())) // #nosec G706 -- base64url of a hash: no control characters
	if os.Getenv("AUTH_JWT_SECRET") != "" {
		log.Printf("AUTH_JWT_SECRET is set but no longer used (access tokens are signed with AUTH_JWT_PRIVATE_KEY): remove it")
	}

	client := db.NewClient()
	if err := client.Prisma.Connect(); err != nil {
		return err
	}
	defer func() {
		if err := client.Prisma.Disconnect(); err != nil {
			log.Printf("failed to disconnect prisma client: %v", err)
		}
	}()

	healthUseCase := usecases.NewGetHealthUseCase(cfg.ServiceName)
	healthController := httpadapter.NewHealthController(healthUseCase)
	sessionRepository := prismaadapter.NewSessionRepository(client)
	sessionUseCase := usecases.NewSessionQueryUseCase(sessionRepository)
	sessionController := httpadapter.NewSessionController(sessionUseCase)
	oauthProviders := oauthadapter.LoadProviders(os.Getenv, log.Printf)
	accountLimiter, err := throttle.NewLimiter(accountAttemptPolicy)
	if err != nil {
		return err
	}
	ipLimiter, err := throttle.NewLimiter(ipAttemptPolicy)
	if err != nil {
		return err
	}
	registrationLimiter, err := throttle.NewLimiter(registrationAttemptPolicy)
	if err != nil {
		return err
	}
	trustedProxies, err := httpadapter.ParseTrustedProxies(os.Getenv("AUTH_TRUSTED_PROXIES"))
	if err != nil {
		return err
	}
	if len(trustedProxies) == 0 {
		log.Printf("AUTH_TRUSTED_PROXIES is empty: clients are identified by their TCP peer, so behind the gateway every client shares the gateway's per-IP attempt limit")
	}

	verificationURL, err := mailadapter.ParseVerificationURL(os.Getenv("AUTH_EMAIL_VERIFICATION_URL"))
	if err != nil {
		return err
	}
	mailer, err := mailadapter.LoadMailer(os.Getenv, log.Printf)
	if err != nil {
		return err
	}

	authUseCase := usecases.NewThrottledAuthUseCase(
		usecases.NewAuthQueryUseCase(sessionRepository, signer, oauthProviders...).WithEmailVerification(mailer, verificationURL),
		accountLimiter, ipLimiter, registrationLimiter, log.Printf,
	)
	authController := httpadapter.NewAuthController(authUseCase)

	router := httpadapter.NewRouter(healthController, sessionController, authController, authUseCase)
	server := bootstrap.NewServer(":"+cfg.HTTPPort, httpadapter.WithClientIP(trustedProxies, router), bootstrap.DefaultServerLimits())

	log.Printf("%s listening on: %s", cfg.ServiceName, cfg.HTTPPort)

	if err := bootstrap.Serve(server, shutdownTimeout); err != nil {
		return err
	}
	log.Printf("%s stopped", cfg.ServiceName)
	return nil
}
