package handlers

import (
	"context"
	"testing"

	"github.com/Silo-Server/silo-server/internal/access"
	"github.com/Silo-Server/silo-server/internal/ebookmail"
	"github.com/Silo-Server/silo-server/internal/models"
	"github.com/Silo-Server/silo-server/internal/userstore"
)

type emailUsers struct{ user *models.User }

func (u emailUsers) GetByID(context.Context, int) (*models.User, error) { return u.user, nil }

type emailGroup struct{ policy access.GroupPolicy }

func (g emailGroup) GetPolicyForUser(context.Context, int) (*access.GroupPolicy, error) {
	return &g.policy, nil
}

type emailProfiles struct {
	userstore.UserStoreProvider
	profiles []userstore.Profile
}

func (p emailProfiles) ForUser(context.Context, int) (userstore.UserStore, error) {
	return emailProfileStore{profiles: p.profiles}, nil
}

type emailProfileStore struct {
	userstore.UserStore
	profiles []userstore.Profile
}

func (s emailProfileStore) ListProfiles(context.Context) ([]userstore.Profile, error) {
	return s.profiles, nil
}

func (s emailProfileStore) GetProfile(_ context.Context, id string) (*userstore.Profile, error) {
	for _, p := range s.profiles {
		if p.ID == id {
			return &p, nil
		}
	}
	return nil, nil
}

// A child profile gets the primary profile's addresses to send to. Everyone
// else, the primary included, keeps their own.
func TestEbookEmailAddressBook(t *testing.T) {
	household := func(primaryIsChild bool) emailProfiles {
		return emailProfiles{profiles: []userstore.Profile{
			{ID: "adult"}, {ID: "child", IsChild: true}, {ID: "primary", IsPrimary: true, IsChild: primaryIsChild},
		}}
	}
	for name, tt := range map[string]struct {
		profiles emailProfiles
		profile  string
		want     string
		readOnly bool
	}{
		"adult":                  {household(false), "adult", "adult", false},
		"child":                  {household(false), "child", "primary", true},
		"primary":                {household(false), "primary", "primary", false},
		"primary marked a child": {household(true), "primary", "primary", false},
		"no primary profile":     {emailProfiles{profiles: []userstore.Profile{{ID: "child", IsChild: true}}}, "child", "", true},
	} {
		got, err := EbookEmailAccounts{Stores: tt.profiles}.EbookEmailAddressBook(t.Context(), ebookmail.Owner{UserID: 1, ProfileID: tt.profile})
		want := ebookmail.AddressBook{Owner: ebookmail.Owner{UserID: 1, ProfileID: tt.want}, ReadOnly: tt.readOnly}
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, want)
		}
	}
}

func TestEbookEmailPolicy(t *testing.T) {
	groups := emailGroup{access.GroupPolicy{EbookEmailAllowed: true, EbookEmailsPerHour: 3}}
	for name, tt := range map[string]struct {
		user models.User
		want ebookmail.Policy
	}{
		"member":           {models.User{Enabled: true, Role: "user", AccessGroupID: new(int64(1))}, ebookmail.Policy{Allowed: true, PerHour: 3}},
		"no group":         {models.User{Enabled: true, Role: "user"}, ebookmail.Policy{}},
		"disabled account": {models.User{Role: "user", AccessGroupID: new(int64(1))}, ebookmail.Policy{}},
		"admin":            {models.User{Enabled: true, Role: models.RoleAdmin}, ebookmail.Policy{Allowed: true, PerHour: access.DefaultEbookEmailsPerHour}},
	} {
		if got, err := (EbookEmailAccounts{Users: emailUsers{&tt.user}, Groups: groups}).EbookEmailPolicy(t.Context(), 1); err != nil || got != tt.want {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, tt.want)
		}
	}
}
