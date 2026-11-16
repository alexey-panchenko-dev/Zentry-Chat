package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	neturl "net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"newsChat/api/internal/database"
)

func TestHTTPPasswordResetSMTPFlow(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = database.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	messages := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		_, _ = fmt.Fprint(conn, "220 localhost ESMTP\r\n")
		reader := bufio.NewReader(conn)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				_, _ = fmt.Fprint(conn, "250 localhost\r\n")
			case strings.HasPrefix(line, "DATA"):
				_, _ = fmt.Fprint(conn, "354 send message\r\n")
				var body strings.Builder
				for {
					line, err = reader.ReadString('\n')
					if err != nil {
						return
					}
					if line == ".\r\n" {
						break
					}
					body.WriteString(line)
				}
				messages <- body.String()
				_, _ = fmt.Fprint(conn, "250 queued\r\n")
			case strings.HasPrefix(line, "QUIT"):
				_, _ = fmt.Fprint(conn, "221 bye\r\n")
				return
			default:
				_, _ = fmt.Fprint(conn, "250 OK\r\n")
			}
		}
	}()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	t.Setenv("SMTP_HOST", "127.0.0.1")
	t.Setenv("SMTP_PORT", port)
	t.Setenv("SMTP_FROM", "no-reply@example.com")
	t.Setenv("SMTP_USERNAME", "")
	t.Setenv("SMTP_PASSWORD", "")
	t.Setenv("COOKIE_SECURE", "false")
	server := httptest.NewServer(newRouter(db))
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	email := fmt.Sprintf("smtp-reset-%d@example.com", time.Now().UnixNano())
	defer db.Exec(context.Background(), `DELETE FROM users WHERE email=$1`, email)
	request := func(path string, data map[string]string, status int) map[string]any {
		t.Helper()
		payload, _ := json.Marshal(data)
		req, err := http.NewRequest("POST", server.URL+"/api/auth/"+path, strings.NewReader(string(payload)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != status {
			t.Fatalf("%s: got %d want %d: %s", path, resp.StatusCode, status, body)
		}
		var result map[string]any
		if len(body) > 0 {
			if err = json.Unmarshal(body, &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	request("register", map[string]string{"name": fmt.Sprintf("smtp_%d", time.Now().UnixNano()), "email": email, "password": "old-password-12345"}, 201)
	request("login", map[string]string{"email": email, "password": "old-password-12345"}, 200)
	// Keep the original session cookie in another client to verify server-side revocation.
	serverURL, err := neturl.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	oldJar, _ := cookiejar.New(nil)
	oldJar.SetCookies(serverURL, jar.Cookies(serverURL))
	oldClient := &http.Client{Jar: oldJar, Timeout: 10 * time.Second}

	response := request("password-reset/request", map[string]string{"email": strings.ToUpper(email)}, 200)
	challenge := response["challenge"].(string)
	if _, ok := response["code"]; ok {
		t.Fatal("code exposed in HTTP response")
	}
	var message string
	select {
	case message = <-messages:
	case <-ctx.Done():
		t.Fatal("no SMTP delivery")
	}
	if !strings.Contains(message, "To: "+email+"\r\n") {
		t.Fatal("wrong email recipient")
	}
	match := regexp.MustCompile(`Код для изменения пароля: ([0-9]{4})`).FindStringSubmatch(message)
	if len(match) != 2 {
		t.Fatal("missing four digit email code")
	}
	request("password-reset/request", map[string]string{"email": email}, 429)
	request("password-reset/verify", map[string]string{"challenge": challenge, "code": "123"}, 400)
	grant := request("password-reset/verify", map[string]string{"challenge": challenge, "code": match[1]}, 200)["grant"].(string)
	request("password-reset/complete", map[string]string{"challenge": challenge, "grant": grant, "password": "short"}, 400)
	request("password-reset/complete", map[string]string{"challenge": challenge, "grant": grant, "password": "new-password-12345"}, 204)
	request("password-reset/complete", map[string]string{"challenge": challenge, "grant": grant, "password": "another-password-12345"}, 400)
	oldResponse, err := oldClient.Get(server.URL + "/api/auth/me")
	if err != nil {
		t.Fatal(err)
	}
	oldResponse.Body.Close()
	if oldResponse.StatusCode != 401 {
		t.Fatal("original session survived password reset")
	}
	request("login", map[string]string{"email": email, "password": "old-password-12345"}, 401)
	request("login", map[string]string{"email": email, "password": "new-password-12345"}, 200)
}
