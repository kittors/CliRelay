package identity

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The platform hands a tenant its first account. Whatever goes wrong with it, a
// mistyped username included, has to be repairable from the tenant list.
func TestPostgresPlatformRepairsATenantAdministrator(t *testing.T) {
	f := newRolesFixture(t)
	ctx := context.Background()

	admins, err := f.TenantAdmins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := admins[f.tenant.ID]; len(got) != 1 || got[0].Username != "roles-admin" || !got[0].MustChangePassword {
		t.Fatalf("administrators of the tenant = %+v", got)
	}
	if got := admins[SystemTenantID]; len(got) != 1 || got[0].ID != SystemUserID {
		t.Fatalf("administrators of the platform = %+v", got)
	}
	admin := admins[f.tenant.ID][0]

	renamed, err := f.UpdateUserProfile(ctx, f.platform, f.tenant.ID, admin.ID, UserProfileInput{Username: ptr(" Meisui "), Version: admin.Version})
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Username != "Meisui" || renamed.DisplayName != admin.DisplayName || renamed.Version != admin.Version+1 {
		t.Fatalf("renamed = %+v", renamed)
	}
	if _, err = f.Login(ctx, "roles-admin", rolesFixturePassword, false, "test"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("login by the old username: %v", err)
	}
	if _, err = f.Login(ctx, "meisui", rolesFixturePassword, false, "test"); err != nil {
		t.Fatalf("login by the new username: %v", err)
	}
	if _, err = f.UpdateUserProfile(ctx, f.platform, f.tenant.ID, admin.ID, UserProfileInput{DisplayName: ptr("X"), Version: admin.Version}); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("rename from a stale list: %v", err)
	}
	for name, input := range map[string]UserProfileInput{
		"spaces inside":   {Username: ptr("mei sui"), Version: renamed.Version},
		"no username":     {Username: ptr("  "), Version: renamed.Version},
		"no display name": {DisplayName: ptr("  "), Version: renamed.Version},
	} {
		if _, err = f.UpdateUserProfile(ctx, f.platform, f.tenant.ID, admin.ID, input); !errors.Is(err, ErrValidation) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err = f.UpdateUserProfile(ctx, f.platform, f.tenant.ID, admin.ID, UserProfileInput{Username: ptr("ADMIN"), Version: renamed.Version}); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("a username of another tenant: %v", err)
	}
	if _, err = f.UpdateUserProfile(ctx, f.platform, SystemTenantID, admin.ID, UserProfileInput{Username: ptr("elsewhere"), Version: renamed.Version}); !errors.Is(err, ErrTenantScope) {
		t.Fatalf("under the wrong tenant: %v", err)
	}
}

func TestPostgresPlatformSetsATenantAdministratorsPassword(t *testing.T) {
	f := newRolesFixture(t)
	ctx := context.Background()
	admins, err := f.TenantAdmins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := admins[f.tenant.ID][0].ID

	// Locked out by typing the old one wrong.
	if _, err = f.db.ExecContext(ctx, `UPDATE users SET failed_login_count = 5, lock_stage = 2, locked_until = ? WHERE id = ?`, time.Now().Add(time.Hour), id); err != nil {
		t.Fatal(err)
	}
	generated, err := f.SetPassword(ctx, f.platform, f.tenant.ID, id, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if err = ValidatePassword(generated); err != nil {
		t.Fatalf("generated password: %v", err)
	}
	login, err := f.Login(ctx, "roles-admin", generated, false, "test")
	if err != nil {
		t.Fatalf("login with the generated password: %v", err)
	}
	if !login.Principal.User.MustChangePassword {
		t.Fatal("a generated password has to be replaced")
	}

	const chosen = "Chosen-Password-789!"
	if again, err := f.SetPassword(ctx, f.platform, f.tenant.ID, id, chosen, false); err != nil || again != "" {
		t.Fatalf("set a chosen password: %q, %v", again, err)
	}
	if _, err = f.Authenticate(ctx, login.AccessToken, ""); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("the session of the old password: %v", err)
	}
	login, err = f.Login(ctx, "roles-admin", chosen, false, "test")
	if err != nil || login.Principal.User.MustChangePassword {
		t.Fatalf("login with the chosen password: %+v, %v", login.Principal.User, err)
	}
	if _, err = f.SetPassword(ctx, f.platform, f.tenant.ID, id, "weak", false); !errors.Is(err, ErrValidation) {
		t.Fatalf("a weak password: %v", err)
	}
}

func TestPostgresTenantRenamesItsOwnAccounts(t *testing.T) {
	f := newRolesFixture(t)
	ctx := context.Background()
	const password = rolesFixturePassword
	login, err := f.Login(ctx, "roles-admin", password, false, "test")
	if err != nil {
		t.Fatal(err)
	}
	owner := login.Principal
	member, _, err := f.CreateUser(ctx, owner, f.tenant.ID, "member", "Member", "Member-Password-123!", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.CreateUser(ctx, owner, f.tenant.ID, "MEMBER", "Again", "Member-Password-123!", nil); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("create a second member: %v", err)
	}
	if member, err = f.UpdateUserProfile(ctx, owner, f.tenant.ID, member.ID, UserProfileInput{Username: ptr("member-2"), DisplayName: ptr("Second"), Version: member.Version}); err != nil || member.Username != "member-2" || member.DisplayName != "Second" {
		t.Fatalf("rename a member: %+v, %v", member, err)
	}
	if _, err = f.UpdateUserProfile(ctx, owner, SystemTenantID, SystemUserID, UserProfileInput{Username: ptr("mine"), Version: 1}); !errors.Is(err, ErrProtectedResource) {
		t.Fatalf("rename the platform's administrator: %v", err)
	}

	// One's own: the display name freely, the username with the password.
	self, err := f.UpdateOwnProfile(ctx, owner, "", UserProfileInput{DisplayName: ptr("Owner"), Version: owner.User.Version})
	if err != nil || self.DisplayName != "Owner" {
		t.Fatalf("own display name: %+v, %v", self, err)
	}
	if _, err = f.UpdateOwnProfile(ctx, owner, "Wrong-Password-1!", UserProfileInput{Username: ptr("owner"), Version: self.Version}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("own username with a wrong password: %v", err)
	}
	if self, err = f.UpdateOwnProfile(ctx, owner, password, UserProfileInput{Username: ptr("owner"), Version: self.Version}); err != nil || self.Username != "owner" {
		t.Fatalf("own username: %+v, %v", self, err)
	}
	if _, err = f.Authenticate(ctx, login.AccessToken, ""); err != nil {
		t.Fatalf("a rename must not sign anybody out: %v", err)
	}
}

func ptr[T any](value T) *T { return &value }
