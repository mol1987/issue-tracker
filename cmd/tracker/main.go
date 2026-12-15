package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joho/godotenv"

	"issue-tracker/internal/server"
	"issue-tracker/internal/tui"
	"issue-tracker/internal/users"
)

const defaultAddr = "127.0.0.1:8080"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fail := func(code int, kind, message string) int {
		json.NewEncoder(stderr).Encode(map[string]string{"error": kind, "message": message})
		return code
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" || args[0] == "-h" {
		fmt.Fprint(stdout, usage)
		return 0
	}

	if len(args) == 1 && args[0] == "serve" {
		if err := serve(stderr); err != nil {
			return fail(1, "server_error", err.Error())
		}
		return 0
	}
	if len(args) == 3 && args[0] == "user" && (args[1] == "create" || args[1] == "rotate" || args[1] == "revoke") {
		db, err := openDatabase()
		if err != nil {
			return fail(1, "database_error", err.Error())
		}
		defer db.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		credential, err := users.Manage(ctx, db, args[1], args[2])
		switch err {
		case users.ErrName:
			return fail(2, "invalid_input", err.Error())
		case users.ErrExists:
			return fail(1, "user_exists", err.Error())
		case users.ErrMissing:
			return fail(1, "user_not_found", err.Error())
		case nil:
			if json.NewEncoder(stdout).Encode(credential) != nil {
				return fail(1, "output_error", "Cannot write the result. Rotate the token if needed.")
			}
			return 0
		default:
			return fail(1, "database_error", "Cannot manage the user. Check database access and apply db/schema.sql.")
		}
	}
	token, base, err := clientSettings()
	if err != nil {
		return fail(2, "configuration", err.Error())
	}
	if token == "" || strings.ContainsAny(token, " \r\n\t") {
		return fail(2, "configuration", "Set TRACKER_TOKEN to your personal token in .env or the environment.")
	}
	board := args[0] == "tui"
	var cmd command
	if board {
		if len(args) > 2 || (len(args) == 2 && args[1] != "--print") {
			return fail(2, "usage", badUsage.Error())
		}
	} else {
		cmd, err = parse(args, stdin)
		if err != nil {
			return fail(2, "usage", err.Error())
		}
	}
	base = strings.TrimRight(base, "/")
	if base == "" {
		base = "http://" + defaultAddr
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		!(u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))) {
		return fail(2, "configuration", "TRACKER_URL must use HTTPS or local HTTP.")
	}
	client := trackerClient{base, token, &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if board {
		if len(args) == 2 {
			sprint, err := client.Load()
			if err != nil {
				return fail(1, "sprint_error", err.Error())
			}
			if err := tui.Print(stdout, sprint); err != nil {
				return fail(1, "output_error", err.Error())
			}
		} else if err := tui.Run(client); err != nil {
			return fail(1, "tui_error", err.Error())
		}
		return 0
	}
	data, err := client.do(cmd)
	if err != nil {
		var apiErr *apiError
		if errors.As(err, &apiErr) {
			stderr.Write(data)
			return 1
		}
		if err == connectionError {
			return fail(1, "connection_error", err.Error())
		}
		return fail(1, "response_error", err.Error())
	}
	if _, err := stdout.Write(data); err != nil {
		return fail(1, "output_error", "Cannot write the result.")
	}
	return 0
}

func clientSettings() (token, base string, err error) {
	token, hasToken := os.LookupEnv("TRACKER_TOKEN")
	base, hasURL := os.LookupEnv("TRACKER_URL")
	if hasToken && hasURL {
		return token, base, nil
	}
	// Keep file credentials out of the environment inherited by external editors.
	values, err := godotenv.Read(".env")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// Parser errors can include the token.
		return "", "", errors.New("Cannot read .env. Check file permissions and KEY=value syntax.")
	}
	if !hasToken {
		token = values["TRACKER_TOKEN"]
	}
	if !hasURL {
		base = values["TRACKER_URL"]
	}
	return token, base, nil
}

func openDatabase() (*sql.DB, error) {
	dsn := os.Getenv("TRACKER_DATABASE_URL")
	if dsn == "" && os.Getenv("PGHOST") == "" && os.Getenv("PGDATABASE") == "" {
		// Match make db-up when running directly from the project directory.
		host, err := filepath.Abs(".postgres")
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(filepath.Join(host, "PG_VERSION")); err != nil {
			return nil, errors.New("Run make db-up or set TRACKER_DATABASE_URL.")
		}
		dsn = "postgres:///issue_tracker?host=" + url.QueryEscape(host)
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, errors.New("Invalid PostgreSQL configuration.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, errors.New("Cannot connect to PostgreSQL. Check TRACKER_DATABASE_URL or run make db-up.")
	}
	return db, nil
}

func serve(stderr io.Writer) error {
	db, err := openDatabase()
	if err != nil {
		return err
	}
	defer db.Close()
	addr := os.Getenv("TRACKER_ADDR")
	if addr == "" {
		addr = defaultAddr
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("Cannot listen on TRACKER_ADDR (%s).", addr)
	}
	fmt.Fprintln(stderr, "Tracker listening on", listener.Addr())
	srv := http.Server{Handler: server.New(db), ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	return srv.Serve(listener)
}
