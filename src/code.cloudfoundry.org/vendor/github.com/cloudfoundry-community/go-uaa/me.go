package uaa

import (
	"net/http"
)

// UserInfo is a protected resource required for OpenID Connect compatibility.
// The response format is defined here: https://openid.net/specs/openid-connect-core-1_0.html#UserInfoResponse.
type UserInfo struct {
	UserID            string               `json:"user_id"`
	Sub               string               `json:"sub"`
	Username          string               `json:"user_name"`
	GivenName         string               `json:"given_name"`
	FamilyName        string               `json:"family_name"`
	Email             string               `json:"email"`
	PhoneNumber       string               `json:"phone_number"`
	PreviousLoginTime int64                `json:"previous_logon_time"`
	Name              string               `json:"name"`
	EmailVerified     *bool                `json:"email_verified,omitempty"`
	Roles             *[]string            `json:"roles,omitempty"`
	UserAttributes    *map[string][]string `json:"user_attributes,omitempty"`

	previousLoginTimeNull bool
}

// NullablePreviousLoginTime returns nil when UAA explicitly returned a null login time.
func (u UserInfo) NullablePreviousLoginTime() *int64 {
	if u.previousLoginTimeNull && u.PreviousLoginTime == 0 {
		return nil
	}
	return &u.PreviousLoginTime
}

// GetMe retrieves the UserInfo for the current user.
func (a *API) GetMe() (*UserInfo, error) {
	u := urlWithPath(*a.TargetURL, "/userinfo")
	u.RawQuery = "scheme=openid"

	var info UserInfo
	wire := struct {
		*UserInfo
		PreviousLoginTime *int64 `json:"previous_logon_time"`
	}{UserInfo: &info, PreviousLoginTime: &info.PreviousLoginTime}
	err := a.doJSON(http.MethodGet, &u, nil, &wire, true)
	if err != nil {
		return nil, err
	}
	info.previousLoginTimeNull = wire.PreviousLoginTime == nil
	return &info, nil
}
