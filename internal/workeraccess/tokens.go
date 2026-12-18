package workeraccess

import (
	"crypto/sha256"
	"errors"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const TokenLifetime = 5 * time.Minute

type Claims struct {
	jwt.Claims
	WorkspaceID  string `json:"workspaceId"`
	Epoch        int64  `json:"epoch"`
	Confirmation struct {
		KeyThumbprint string `json:"jkt"`
	} `json:"cnf"`
}

type Issuer struct {
	key      []byte
	issuer   string
	audience string
}

func NewIssuer(masterKey []byte, publicURL string) (*Issuer, error) {
	if len(masterKey) < 32 || publicURL == "" {
		return nil, errors.New("worker token issuer requires a master key and public URL")
	}
	hasher := sha256.New()
	hasher.Write([]byte("command-center/worker-access/v1:"))
	hasher.Write(masterKey)
	return &Issuer{key: hasher.Sum(nil), issuer: publicURL, audience: publicURL + "/internal/worker"}, nil
}

func (i *Issuer) Issue(workerID, workspaceID, keyThumbprint string, epoch int64, now time.Time) (string, error) {
	if i == nil || workerID == "" || workspaceID == "" || keyThumbprint == "" || epoch < 0 {
		return "", errors.New("invalid worker token claims")
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.HS256, Key: i.key}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return "", err
	}
	claims := Claims{
		Claims: jwt.Claims{
			Issuer: i.issuer, Subject: workerID, Audience: jwt.Audience{i.audience},
			IssuedAt: jwt.NewNumericDate(now), Expiry: jwt.NewNumericDate(now.Add(TokenLifetime)),
		},
		WorkspaceID: workspaceID, Epoch: epoch,
	}
	claims.Confirmation.KeyThumbprint = keyThumbprint
	return jwt.Signed(signer).Claims(claims).Serialize()
}

func (i *Issuer) Verify(raw string, now time.Time) (Claims, error) {
	if i == nil || raw == "" {
		return Claims{}, errors.New("missing worker token")
	}
	token, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.HS256})
	if err != nil || len(token.Headers) != 1 {
		return Claims{}, errors.New("invalid worker token")
	}
	var claims Claims
	if err := token.Claims(i.key, &claims); err != nil {
		return Claims{}, errors.New("invalid worker token signature")
	}
	if claims.Expiry == nil || claims.IssuedAt == nil ||
		claims.Expiry.Time().After(claims.IssuedAt.Time().Add(TokenLifetime)) ||
		claims.IssuedAt.Time().After(now.Add(30*time.Second)) ||
		claims.Subject == "" || claims.WorkspaceID == "" ||
		claims.Confirmation.KeyThumbprint == "" || claims.Epoch < 0 ||
		len(claims.Audience) != 1 || claims.Audience[0] != i.audience ||
		claims.Claims.ValidateWithLeeway(jwt.Expected{Issuer: i.issuer, AnyAudience: jwt.Audience{i.audience}, Time: now}, 0) != nil {
		return Claims{}, errors.New("invalid worker token claims")
	}
	return claims, nil
}
