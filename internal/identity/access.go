package identity

import (
	"context"

	"ant-queen/internal/config"
	"ant-queen/internal/store"
)

// What a person may do in queen is decided by their roles (docs/worker-roles.md): console access, whether they
// may use tools, and which models. The config file keeps its own lists (owner_subjects, owner_groups and so
// on) as a way in that no role can take away, so a wrong role never locks everyone out of the console.

// consoleFor works out a person's console role, whether they may read conversations, and whether the identity
// provider is authoritative for the role (it is rewritten at every sign-in rather than only the first). It is
// the higher of what the config file gives and what the person's roles give. A person that neither names gets
// RoleNone.
func (a *Auth) consoleFor(ctx context.Context, c config.Auth, issuer, subject string, groups []string) (role string, payload, managed bool, err error) {
	role, payload, managed = rolesFor(c, subject, groups)
	if role == RoleViewer && !payload {
		// rolesFor falls back to Viewer for a person it does not name; that is no longer a console role.
		role = RoleNone
	}
	userID, err := a.Store.UserIDBySubject(ctx, issuer, subject)
	if err != nil {
		return "", false, false, err
	}
	acc, err := a.Store.ResolveAccess(ctx, userID, groups)
	if err != nil {
		return "", false, false, err
	}
	role = higher(role, acc.Console)
	payload = payload || acc.ReadConversations || role == RoleAdmin || role == RoleOwner
	if !managed {
		if managed, err = a.Store.HasConsoleGroupRoles(ctx); err != nil {
			return "", false, false, err
		}
	}
	return role, payload, managed, nil
}

func higher(a, b string) string {
	if store.MaxConsole(a, b) == b {
		return b
	}
	return a
}

// mayUseTools is the sign-in gate for tools: the reason a person is refused, or "" when they may sign in. A
// person may use tools when at least one of their roles has a tool set.
func (a *Auth) mayUseTools(ctx context.Context, userID string, groups []string) (string, error) {
	acc, err := a.Store.ResolveAccess(ctx, userID, groups)
	if err != nil {
		return "", err
	}
	if !acc.Tools {
		return "None of your roles allows using tools.", nil
	}
	return "", nil
}

// Access says what a person with this subject and these groups would get, for the Roles page preview. userID
// is empty for "someone in these groups".
type AccessPreview struct {
	Console           string           `json:"console"`
	ReadConversations bool             `json:"read_conversations"`
	Managed           bool             `json:"managed"`
	ByConfig          bool             `json:"by_config"`
	Access            store.RoleAccess `json:"access"`
}

// Preview applies the roles and the config file as they are now. It changes nothing.
func (a *Auth) Preview(ctx context.Context, issuer, subject, userID string, groups []string) (AccessPreview, error) {
	c := a.effective(ctx)
	cfgRole, cfgPayload, _ := rolesFor(c, subject, groups)
	acc, err := a.Store.ResolveAccess(ctx, userID, groups)
	if err != nil {
		return AccessPreview{}, err
	}
	role, payload, managed, err := a.consoleFor(ctx, c, issuer, subject, groups)
	if err != nil {
		return AccessPreview{}, err
	}
	return AccessPreview{
		Console: role, ReadConversations: payload, Managed: managed,
		ByConfig: cfgRole != RoleViewer || cfgPayload, Access: acc,
	}, nil
}
