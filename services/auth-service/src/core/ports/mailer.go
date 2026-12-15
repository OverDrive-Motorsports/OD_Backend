/**
##
## OverDrive 2026
## All Technical rights reserved
##
## mailer.go - Port of the outgoing email sender.
##
*/

package ports

import (
	"context"
	"overdrive/services/auth-service/src/core/domain"
)

// Mailer sends an email. The context bounds the whole delivery.
type Mailer interface {
	Send(ctx context.Context, email domain.Email) error
}
