package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func request() *http.Request {
	return httptest.NewRequest("POST", "http://localhost:5279/", nil)
}

func TestDefaultAuthManagerAcceptsEverything(t *testing.T) {
	manager := NewDefaultAuthManager()
	if _, ok := manager.(*DefaultAuthManager); !ok {
		t.Fatalf("NewDefaultAuthManager returned %T", manager)
	}

	req := request()
	if _, ok := manager.ValidateUser(req); !ok {
		t.Fatal("the default manager must accept every user")
	}
	if _, ok := manager.ValidateAdminUser(req); !ok {
		t.Fatal("the default manager must accept every admin user")
	}
}

func TestNewAdminAuthManagerStoresCredentials(t *testing.T) {
	manager, ok := NewAdminAuthManager("admin", "s3cret").(*AdminAuthManager)
	if !ok {
		t.Fatal("NewAdminAuthManager must return an *AdminAuthManager")
	}
	if manager.UsernameAdmin != "admin" {
		t.Errorf("UsernameAdmin = %q, want %q", manager.UsernameAdmin, "admin")
	}
	if manager.PasswordAdmin != "s3cret" {
		t.Errorf("PasswordAdmin = %q, want %q", manager.PasswordAdmin, "s3cret")
	}
}

func TestAdminAuthManagerOnlyAuthenticatesAdminEndpoints(t *testing.T) {
	manager := NewAdminAuthManager("admin", "s3cret")

	// Any request may use regular user endpoints.
	if _, ok := manager.ValidateUser(request()); !ok {
		t.Fatal("a plain request must be allowed as a user")
	}
}

func TestAdminAuthManagerBasicAuth(t *testing.T) {
	manager := NewAdminAuthManager("admin", "s3cret")
	for _, tc := range []struct {
		name, user, pass string
		want             bool
	}{
		{"right credentials", "admin", "s3cret", true},
		{"wrong password", "admin", "nope", false},
		{"wrong user", "root", "s3cret", false},
		{"empty password", "admin", "", false},
		{"empty both", "", "", false},
	} {
		req := request()
		req.SetBasicAuth(tc.user, tc.pass)
		if _, ok := manager.ValidateAdminUser(req); ok != tc.want {
			t.Errorf("%s: admin=%v, want %v", tc.name, ok, tc.want)
		}
	}
}

func TestAdminAuthManagerRejectsMissingAuth(t *testing.T) {
	manager := NewAdminAuthManager("admin", "s3cret")

	req := request()
	if _, ok := manager.ValidateAdminUser(req); ok {
		t.Fatal("a request without credentials must not be admin")
	}

	req = request()
	req.Header.Set("Authorization", "Bearer s3cret")
	if _, ok := manager.ValidateAdminUser(req); ok {
		t.Fatal("a non-basic Authorization header must not be accepted")
	}
}

func TestAdminAuthManagerNeverAcceptsEmptyConfiguration(t *testing.T) {
	manager := NewAdminAuthManager("", "")
	for _, tc := range []struct {
		name    string
		hasAuth bool
		user    string
		pass    string
	}{
		{"no credentials", false, "", ""},
		{"empty credentials", true, "", ""},
		{"non-empty credentials", true, "admin", "s3cret"},
	} {
		req := request()
		if tc.hasAuth {
			req.SetBasicAuth(tc.user, tc.pass)
		}
		if _, ok := manager.ValidateAdminUser(req); ok {
			t.Errorf("%s: empty configuration must not authenticate", tc.name)
		}
	}
}

func TestUserAuthManagerRejectsPlainRequestsByDefault(t *testing.T) {
	manager := &UserAuthManager{}
	if _, ok := manager.ValidateAdminUser(request()); ok {
		t.Fatal("a plain request must not be admin")
	}
	if _, ok := manager.ValidateUser(request()); ok {
		t.Fatal("a plain request must not be a user")
	}
}
