package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/execx"
)

type loginJSONOutput struct {
	Origin   string `json:"origin"`
	Name     string `json:"name,omitempty"`
	Email    string `json:"email,omitempty"`
	Scope    string `json:"scope"`
	Headless bool   `json:"headless"`
}

type logoutJSONOutput struct {
	Origin    string `json:"origin"`
	SignedOut bool   `json:"signed_out"`
}

func (a *App) authService() AuthService {
	if a.AuthService != nil {
		return a.AuthService
	}
	var env []string
	if a.Environ != nil {
		env = a.Environ()
	} else if osRunner, ok := a.Runner.(*execx.OSRunner); ok && osRunner != nil && osRunner.BaseEnv != nil {
		env = osRunner.BaseEnv
	}
	return auth.New(auth.Options{
		Runner:  a.Runner,
		Printer: a.Printer,
		GOOS:    a.GOOS,
		Env:     env,
	})
}

func newLoginCommand(app *App) *cobra.Command {
	var (
		origin   string
		headless bool
		name     string
		email    string
	)

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Connect to your account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc := app.authService()
			res, err := svc.Login(cmd.Context(), auth.LoginOptions{
				Origin:    origin,
				Headless:  headless,
				NoBrowser: app.NoBrowser(),
				Name:      name,
				Email:     email,
			})
			if err != nil {
				if errors.Is(err, auth.ErrInvalidOrigin) {
					return WrapError("invalid_origin", "Invalid account URL.", err).
						WithDetails(err.Error())
				}
				return WrapError("login_failed", "Could not connect to your account.", err).
					WithDetails(err.Error())
			}

			if app.Printer.IsJSON() {
				return app.Printer.SuccessJSON("login", loginJSONOutput{
					Origin:   res.Origin,
					Name:     res.Name,
					Email:    res.Email,
					Scope:    res.Scope,
					Headless: res.Headless,
				})
			}

			if res.ToolsInstalled {
				app.Printer.Step("Installing required tools")
			}
			app.Printer.Step("Connecting to your account")
			app.Printer.Linef("Signed in to %s.", res.Origin)
			if identity := formatAccountIdentity(res.Name, res.Email); identity != "" {
				app.Printer.Linef("Account: %s", identity)
			}
			switch res.Scope {
			case auth.ScopePublish:
				app.Printer.Line("Access: Shared Preview and Live Website")
			case auth.ScopePreview:
				app.Printer.Line("Access: Shared Preview (Live Website protected)")
			}
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&origin, "origin", auth.DefaultOrigin, "Account service URL")
	f.BoolVar(&headless, "headless", false, "Sign in without opening a browser automatically")
	f.StringVar(&name, "name", "", "Your name for saved website revisions")
	f.StringVar(&email, "email", "", "Your email address for saved website revisions")

	return cmd
}

func newLogoutCommand(app *App) *cobra.Command {
	var origin string

	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Sign out of your account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc := app.authService()
			res, err := svc.Logout(cmd.Context(), origin)
			if err != nil {
				if errors.Is(err, auth.ErrInvalidOrigin) {
					return WrapError("invalid_origin", "Invalid account URL.", err).
						WithDetails(err.Error())
				}
				return WrapError("logout_failed", "Could not sign out of your account.", err).
					WithDetails(err.Error())
			}

			if app.Printer.IsJSON() {
				return app.Printer.SuccessJSON("logout", logoutJSONOutput{
					Origin:    res.Origin,
					SignedOut: true,
				})
			}

			app.Printer.Step("Signing out of your account")
			app.Printer.Linef("Signed out of %s.", res.Origin)
			return nil
		},
	}

	cmd.Flags().StringVar(&origin, "origin", auth.DefaultOrigin, "Account service URL")

	return cmd
}

func formatAccountIdentity(name, email string) string {
	name = strings.TrimSpace(name)
	email = strings.TrimSpace(email)
	switch {
	case name != "" && email != "":
		return fmt.Sprintf("%s <%s>", name, email)
	case name != "":
		return name
	case email != "":
		return email
	default:
		return ""
	}
}
