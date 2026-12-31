package auth

import (
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/authutil"
	"github.com/golang-jwt/jwt/v5"
)

const userTokenLifetime = 24 * time.Hour

func signUserToken(jwtSecret []byte, email string, now time.Time) (string, error) {
	return signUserTokenForSub(jwtSecret, authutil.UserID(email), now)
}

func signUserTokenForSub(jwtSecret []byte, sub string, now time.Time) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": sub,
		"exp": now.Add(userTokenLifetime).Unix(),
	})
	return token.SignedString(jwtSecret)
}
