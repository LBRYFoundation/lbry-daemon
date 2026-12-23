package auth

import (
	"crypto/subtle"
	"net/http"
)

type User struct {
}

// DefaultAuthManager No authentication at all
type DefaultAuthManager struct{}

// AdminAuthManager Only authentication on admin endpoints with a single admin user
type AdminAuthManager struct {
	UsernameAdmin string
	PasswordAdmin string
}

// UserAuthManager Authentication on every user endpoint, including admin endpoints
type UserAuthManager struct {
	Users []*User
}

var _ AuthManager = (*DefaultAuthManager)(nil)
var _ AuthManager = (*AdminAuthManager)(nil)
var _ AuthManager = (*UserAuthManager)(nil)

func NewDefaultAuthManager() AuthManager {
	return &DefaultAuthManager{}
}

func NewAdminAuthManager(username string, password string) AuthManager {
	return &AdminAuthManager{
		UsernameAdmin: username, //environment.AdminUsername(),
		PasswordAdmin: password, //environment.AdminPassword(),
	}
}

func (authManager *DefaultAuthManager) ValidateUser(*http.Request) (*User, bool) {
	return nil, true
}

func (authManager *DefaultAuthManager) ValidateAdminUser(*http.Request) (*User, bool) {
	return nil, true
}

func (authManager *AdminAuthManager) ValidateUser(*http.Request) (*User, bool) {
	return nil, true
}

func (authManager *AdminAuthManager) ValidateAdminUser(req *http.Request) (*User, bool) {
	username, password, hasBasic := req.BasicAuth()
	if hasBasic && username != "" && password != "" {
		userOK := subtle.ConstantTimeCompare([]byte(username), []byte(authManager.UsernameAdmin))
		passOK := subtle.ConstantTimeCompare([]byte(password), []byte(authManager.PasswordAdmin))

		if userOK&passOK == 1 {
			return nil, true
		}
	}
	return nil, false
}

func (authManager *UserAuthManager) ValidateUser(req *http.Request) (*User, bool) {
	// TODO: Implement real user validation
	return nil, false
}

func (authManager *UserAuthManager) ValidateAdminUser(req *http.Request) (*User, bool) {
	// TODO: Implement real admin user validation
	return nil, false
}
