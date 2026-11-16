package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

var ErrResetCode = errors.New("invalid or expired reset code")
var ErrResetCooldown = errors.New("reset cooldown")
var ErrMailUnavailable = errors.New("mail unavailable")

type ResetMailer interface {
	SendReset(context.Context, string, string) error
}

func resetToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
func resetDigest(value string) []byte { sum := sha256.Sum256([]byte(value)); return sum[:] }

// Locks the account so concurrent sends cannot bypass its persistent cooldown.
func (s *Service) RequestPasswordReset(ctx context.Context, email string, mailer ResetMailer) (string, error) {
	challenge, err := resetToken()
	if err != nil {
		return "", err
	}
	if mailer == nil {
		return "", ErrMailUnavailable
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(context.Background())
	var id string
	err = tx.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1 FOR UPDATE`, email).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return challenge, nil
	}
	if err != nil {
		return "", err
	}
	var cooling bool
	err = tx.QueryRow(ctx, `SELECT sent_at > now()-interval '60 seconds' FROM password_resets WHERE user_id=$1`, id).Scan(&cooling)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if cooling {
		return "", ErrResetCooldown
	}
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", err
	}
	code := fmt.Sprintf("%04d", n.Int64())
	_, err = tx.Exec(ctx, `INSERT INTO password_resets(user_id,challenge_hash,code_hash,expires_at) VALUES($1,$2,$3,now()+interval '5 minutes')
 ON CONFLICT(user_id) DO UPDATE SET challenge_hash=EXCLUDED.challenge_hash,code_hash=EXCLUDED.code_hash,grant_hash=NULL,attempts=0,expires_at=EXCLUDED.expires_at,sent_at=now()`, id, resetDigest(challenge), resetDigest(challenge+":"+code))
	if err != nil {
		return "", err
	}
	if err = mailer.SendReset(ctx, email, code); err != nil {
		return "", fmt.Errorf("%w: %v", ErrMailUnavailable, err)
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	return challenge, nil
}

func (s *Service) VerifyPasswordReset(ctx context.Context, challenge, code string) (string, error) {
	if !validToken(challenge) || len(code) != 4 {
		return "", ErrResetCode
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return "", ErrResetCode
		}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(context.Background())
	var stored []byte
	var attempts int
	var expires time.Time
	var verified bool
	err = tx.QueryRow(ctx, `SELECT code_hash,attempts,expires_at,grant_hash IS NOT NULL FROM password_resets WHERE challenge_hash=$1 FOR UPDATE`, resetDigest(challenge)).Scan(&stored, &attempts, &expires, &verified)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrResetCode
	}
	if err != nil {
		return "", err
	}
	if attempts >= 5 || verified || !time.Now().Before(expires) {
		return "", ErrResetCode
	}
	if subtle.ConstantTimeCompare(stored, resetDigest(challenge+":"+code)) != 1 {
		if _, err = tx.Exec(ctx, `UPDATE password_resets SET attempts=attempts+1 WHERE challenge_hash=$1`, resetDigest(challenge)); err != nil {
			return "", err
		}
		if err = tx.Commit(ctx); err != nil {
			return "", err
		}
		return "", ErrResetCode
	}
	grant, err := resetToken()
	if err != nil {
		return "", err
	}
	if _, err = tx.Exec(ctx, `UPDATE password_resets SET grant_hash=$2,expires_at=now()+interval '5 minutes' WHERE challenge_hash=$1`, resetDigest(challenge), resetDigest(grant)); err != nil {
		return "", err
	}
	return grant, tx.Commit(ctx)
}

func (s *Service) CompletePasswordReset(ctx context.Context, challenge, grant, password string) error {
	if !validToken(challenge) || !validToken(grant) {
		return ErrResetCode
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	// Use the same account lock order as sends and logins.
	var id string
	err = tx.QueryRow(ctx, `SELECT u.id::text FROM users u JOIN password_resets p ON p.user_id=u.id WHERE p.challenge_hash=$1 FOR UPDATE OF u`, resetDigest(challenge)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrResetCode
	}
	if err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `DELETE FROM password_resets WHERE user_id=$1 AND challenge_hash=$2 AND grant_hash=$3 AND expires_at>now()`, id, resetDigest(challenge), resetDigest(grant))
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrResetCode
	}
	if _, err = tx.Exec(ctx, `UPDATE users SET password_hash=$2 WHERE id=$1`, id, string(hash)); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
