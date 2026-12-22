package larkauth

import (
	"context"

	auth "github.com/nwverse/persona/server/extensions/lark/larkauth"
	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/larksyncwire"
	"github.com/nwverse/persona/server/internal/modules/lark/feishubot"
)

func (u *UserAuth) appClient(app larksyncwire.App) *feishubot.Client {
	if app.Tokens != nil {
		return feishubot.NewWithTokens(app.AppID, app.Tokens, u.openBase(app)).WithHTTP(u.http)
	}
	return feishubot.New(app.AppID, app.AppSecret, u.openBase(app)).WithHTTP(u.http)
}

// GrantedUserScopes reads the permissions opened for users on this app.
func (u *UserAuth) GrantedUserScopes(ctx context.Context, app larksyncwire.App) ([]string, error) {
	return u.appClient(app).GrantedUserScopes(ctx)
}

// ConfigureRedirect adds redirectURI and scopes (as user scopes) to app and publishes a version, through the app's
// own config API (feishubot.Client.ConfigureUserAccess).
//
// MissingPatch is set when nothing could be changed and the owner's help is the way on: the app lacks
// application:application:patch, or it is on a private deployment whose console is not ours to configure. Either way
// the caller tries the device flow when it holds the app secret, then shows ConsoleURL (the two clouds only) for the
// owner to add the redirect URL. Other failures are in Detail. A failed publish can still report Configured when
// the config patch succeeded.
func (u *UserAuth) ConfigureRedirect(ctx context.Context, app larksyncwire.App, redirectURI string, scopes []string) larksyncwire.RedirectReport {
	// The console follows the app's cloud even when the calls go elsewhere (u.open, tests).
	rep := u.appClient(app).WithConsole(botcard.ConsoleURL(app.Domain)).ConfigureUserAccess(ctx, redirectURI, scopes)
	return larksyncwire.RedirectReport(auth.RedirectResult(botcard.AppConsoleURL(app.Domain, app.AppID), auth.Configuration{
		Configured: rep.Configured, Published: rep.Published, Skipped: rep.Skipped, Issue: auth.ConfigureIssue(rep.Issue),
	}))
}
