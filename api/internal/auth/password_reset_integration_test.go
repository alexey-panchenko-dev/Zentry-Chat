package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"newsChat/api/internal/database"
)

type resetTestMailer struct {
	code, recipient string
	fail            bool
	sends           int
}

func (m *resetTestMailer) SendReset(_ context.Context, email, code string) error {
	if m.fail {
		return errors.New("SMTP rejected")
	}
	m.code = code
	m.recipient = email
	m.sends++
	return nil
}

func TestPasswordResetLifecycle(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = database.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	s := New(db)
	email := fmt.Sprintf("reset-%d@example.com", time.Now().UnixNano())
	u, err := s.Register(ctx, "reset", email, "old-password-12345")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, u.ID)
	mailer := &resetTestMailer{}
	request := func() string {
		t.Helper()
		token, err := s.RequestPasswordReset(ctx, email, mailer)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	age := func() {
		t.Helper()
		if _, err := db.Exec(ctx, `UPDATE password_resets SET sent_at=now()-interval '61 seconds' WHERE user_id=$1`, u.ID); err != nil {
			t.Fatal(err)
		}
	}
	_, session1, _, err := s.Login(ctx, email, "old-password-12345")
	if err != nil {
		t.Fatal(err)
	}
	_, session2, _, err := s.Login(ctx, email, "old-password-12345")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.RequestPasswordReset(ctx, email, nil); !errors.Is(err, ErrMailUnavailable) {
		t.Fatalf("missing mailer: %v", err)
	}
	mailer.fail = true
	if _, err = s.RequestPasswordReset(ctx, email, mailer); !errors.Is(err, ErrMailUnavailable) {
		t.Fatalf("failed mail: %v", err)
	}
	mailer.fail = false
	token := request()
	if mailer.recipient != email || len(mailer.code) != 4 {
		t.Fatal("wrong delivery")
	}
	if _, err = s.RequestPasswordReset(ctx, email, mailer); !errors.Is(err, ErrResetCooldown) {
		t.Fatalf("cooldown: %v", err)
	}
	wrong := "0000"
	if wrong == mailer.code {
		wrong = "0001"
	}
	for i := 0; i < 5; i++ {
		if _, err = s.VerifyPasswordReset(ctx, token, wrong); !errors.Is(err, ErrResetCode) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err = s.VerifyPasswordReset(ctx, token, mailer.code); !errors.Is(err, ErrResetCode) {
		t.Fatalf("five attempt lock: %v", err)
	}
	age()
	oldToken := token
	token = request()
	if _, err = s.VerifyPasswordReset(ctx, oldToken, mailer.code); !errors.Is(err, ErrResetCode) {
		t.Fatalf("old code: %v", err)
	}
	if _, err = db.Exec(ctx, `UPDATE password_resets SET expires_at=now()-interval '1 second' WHERE user_id=$1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.VerifyPasswordReset(ctx, token, mailer.code); !errors.Is(err, ErrResetCode) {
		t.Fatalf("expiry: %v", err)
	}
	age()
	token = request()
	if err = s.CompletePasswordReset(ctx, token, token, "new-password-12345"); !errors.Is(err, ErrResetCode) {
		t.Fatalf("without grant: %v", err)
	}
	grant, err := s.VerifyPasswordReset(ctx, token, mailer.code)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.VerifyPasswordReset(ctx, token, mailer.code); !errors.Is(err, ErrResetCode) {
		t.Fatalf("code reuse: %v", err)
	}
	if err = s.CompletePasswordReset(ctx, token, grant, "new-password-12345"); err != nil {
		t.Fatal(err)
	}
	if err = s.CompletePasswordReset(ctx, token, grant, "another-password-12345"); !errors.Is(err, ErrResetCode) {
		t.Fatalf("grant reuse: %v", err)
	}
	for _, token := range []string{session1, session2} {
		if _, err = s.CurrentUser(ctx, token); !errors.Is(err, ErrSession) {
			t.Fatalf("old session: %v", err)
		}
	}
	if _, _, _, err = s.Login(ctx, email, "old-password-12345"); !errors.Is(err, ErrCredentials) {
		t.Fatalf("old password: %v", err)
	}
	if _, _, _, err = s.Login(ctx, email, "new-password-12345"); err != nil {
		t.Fatalf("new password: %v", err)
	}
	// A login racing a reset must never leave an old-password session alive.
	token = request()
	grant, err = s.VerifyPasswordReset(ctx, token, mailer.code)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(2)
	var loginToken string
	var loginErr, resetErr error
	go func() {
		defer workers.Done()
		<-start
		_, loginToken, _, loginErr = s.Login(ctx, email, "new-password-12345")
	}()
	go func() {
		defer workers.Done()
		<-start
		resetErr = s.CompletePasswordReset(ctx, token, grant, "raced-password-12345")
	}()
	close(start)
	workers.Wait()
	if resetErr != nil {
		t.Fatal(resetErr)
	}
	if loginErr != nil && !errors.Is(loginErr, ErrCredentials) {
		t.Fatal(loginErr)
	}
	if loginErr == nil {
		if _, err = s.CurrentUser(ctx, loginToken); !errors.Is(err, ErrSession) {
			t.Fatalf("racing session survived: %v", err)
		}
	}
	if _, _, _, err = s.Login(ctx, email, "raced-password-12345"); err != nil {
		t.Fatal(err)
	}

	sends := mailer.sends
	unknown, err := s.RequestPasswordReset(ctx, "unknown-"+email, mailer)
	if err != nil || !validToken(unknown) || mailer.sends != sends {
		t.Fatalf("unknown account: %v", err)
	}
	if _, err = s.VerifyPasswordReset(ctx, unknown, "1234"); !errors.Is(err, ErrResetCode) {
		t.Fatalf("unknown verify: %v", err)
	}
}
