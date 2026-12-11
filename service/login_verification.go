package service

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"gorm.io/gorm"
)

const LoginVerificationTTL = 5 * time.Minute

const OAuthPasswordSetupPurpose = "oauth_password_setup"

type OAuthPasswordSetupPayload struct {
	UserID             int    `json:"user_id"`
	AuthVersion        int64  `json:"auth_version"`
	LoginVerified      bool   `json:"login_verified"`
	VerificationMethod string `json:"verification_method,omitempty"`
}

type OAuthPasswordSetupChallenge struct {
	RequireRegistration bool   `json:"require_registration"`
	ExistingUser        bool   `json:"existing_user"`
	FlowToken           string `json:"flow_token"`
	ExpiresAt           int64  `json:"expires_at"`
	ProviderName        string `json:"provider_name"`
	Username            string `json:"username"`
	Email               string `json:"email"`
	UserID              int    `json:"-"`
}

type LoginVerificationResult struct {
	Bundle        *AuthBundle
	Migration     *LegacyGitHubMigration
	PasswordSetup *OAuthPasswordSetupChallenge
}

// CreateOAuthPasswordSetupChallenge is called after the shared login policy
// succeeds. The version-bound grant contains no passwords or provider tokens.
func CreateOAuthPasswordSetupChallenge(tx *gorm.DB, user *model.User, provider, verificationMethod string) (*OAuthPasswordSetupChallenge, error) {
	if user == nil || user.Id <= 0 || user.AuthVersion <= 0 {
		return nil, model.ErrAuthFlowInvalid
	}
	name := "WeChat"
	if provider == "wechat" {
		if !common.WeChatAuthEnabled {
			return nil, model.ErrAuthFlowInvalid
		}
	} else {
		configured := oauth.GetProvider(provider)
		if configured == nil || !configured.IsEnabled() {
			return nil, model.ErrAuthFlowInvalid
		}
		name = configured.GetName()
	}
	payload, err := common.Marshal(OAuthPasswordSetupPayload{
		UserID: user.Id, AuthVersion: user.AuthVersion, LoginVerified: true, VerificationMethod: verificationMethod,
	})
	if err != nil {
		return nil, err
	}
	expiresAt := time.Now().Add(LoginVerificationTTL)
	token, _, err := model.CreateAuthFlowWithTx(tx, model.AuthFlowCreate{
		Purpose: OAuthPasswordSetupPurpose, Provider: provider, Intent: model.AuthFlowIntentLogin,
		UserId: user.Id, Payload: string(payload), ExpiresAt: expiresAt,
	})
	if err != nil {
		return nil, err
	}
	return &OAuthPasswordSetupChallenge{
		RequireRegistration: true, ExistingUser: true, FlowToken: token, ExpiresAt: expiresAt.Unix(),
		ProviderName: name, Username: user.Username, Email: user.Email, UserID: user.Id,
	}, nil
}

type LoginChallenge struct {
	RequireVerification bool                       `json:"require_verification"`
	FlowToken           string                     `json:"flow_token"`
	ExpiresAt           int64                      `json:"expires_at"`
	Methods             []VerificationMethodOption `json:"methods"`
}

// LegacyGitHubMigration is a GitHub binding rewrite from the stored login name
// to the numeric account ID. On the login path it waits for the login
// verification and is written in the transaction that issues the next login grant.
type LegacyGitHubMigration struct {
	GitHubID string
	LegacyID string
}

// loginFlowPayload stays comparable; completion compares it with the bound copy.
type loginFlowPayload struct {
	AuthVersion int64  `json:"auth_version"`
	LoginMethod string `json:"login_method"`
	// The GitHub binding rewrite waiting for this verification, if any.
	PendingGitHubID       string `json:"pending_github_id,omitempty"`
	PendingGitHubLegacyID string `json:"pending_github_legacy_id,omitempty"`
}

// LoginVerification is server-owned state read from a primary-authenticated flow.
// It is never constructed from a user ID or an authentication claim in a request.
type LoginVerification struct {
	Flow    *model.AuthFlow
	State   *model.UserVerificationState
	payload loginFlowPayload
}

func StartLoginVerification(user *model.User, loginMethod string, migration *LegacyGitHubMigration) (*LoginChallenge, error) {
	if user == nil || user.Id <= 0 || user.AuthVersion <= 0 || loginMethod == "" {
		return nil, model.ErrAuthFlowInvalid
	}
	state, err := model.GetUserVerificationState(user.Id)
	if err != nil {
		return nil, err
	}
	if state.Status != common.UserStatusEnabled || state.AuthVersion != user.AuthVersion {
		return nil, model.ErrUserSessionInactive
	}
	methods, err := securityVerificationPolicy(VerificationScopeLogin, *state)
	if err != nil || len(methods) == 0 {
		if err == nil && migration != nil {
			// The rewrite is written only after a verification, so a login that
			// no longer requires one cannot carry it.
			return nil, ErrVerificationUnavailable
		}
		return nil, err
	}
	available := false
	for _, method := range methods {
		available = available || method.Available
	}
	if !available {
		return nil, ErrVerificationUnavailable
	}
	payload := loginFlowPayload{AuthVersion: state.AuthVersion, LoginMethod: loginMethod}
	if migration != nil {
		payload.PendingGitHubID, payload.PendingGitHubLegacyID = migration.GitHubID, migration.LegacyID
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	expiresAt := time.Now().Add(LoginVerificationTTL)
	token, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeLoginVerification, UserId: user.Id,
		Payload: string(encoded), ExpiresAt: expiresAt,
	})
	if err != nil {
		return nil, err
	}
	return &LoginChallenge{RequireVerification: true, FlowToken: token, ExpiresAt: expiresAt.Unix(), Methods: methods}, nil
}

func RequireLoginVerification(token, method string) (*LoginVerification, error) {
	flow, err := model.GetAuthFlow(token, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeLoginVerification})
	if err != nil {
		return nil, err
	}
	var payload loginFlowPayload
	if err := common.UnmarshalJsonStr(flow.Payload, &payload); err != nil || payload.AuthVersion <= 0 || payload.LoginMethod == "" {
		return nil, model.ErrAuthFlowInvalid
	}
	state, err := model.GetUserVerificationState(flow.UserId)
	if err != nil {
		return nil, err
	}
	if state.Status != common.UserStatusEnabled || state.AuthVersion != payload.AuthVersion {
		return nil, model.ErrUserSessionInactive
	}
	if err := requireLoginVerificationMethod(state, method); err != nil {
		return nil, err
	}
	return &LoginVerification{Flow: flow, State: state, payload: payload}, nil
}

func requireLoginVerificationMethod(state *model.UserVerificationState, method string) error {
	methods, err := securityVerificationPolicy(VerificationScopeLogin, *state)
	if err != nil {
		return err
	}
	for _, option := range methods {
		if option.Method != method {
			continue
		}
		if !option.Available {
			return ErrVerificationUnavailable
		}
		return nil
	}
	return ErrProofMethod
}

func VerifyLoginCode(token, code, ip, userAgent string) (*LoginVerificationResult, error) {
	verification, err := RequireLoginVerification(token, VerificationMethodTwoFA)
	if err != nil {
		return nil, err
	}
	twoFA, err := model.GetTwoFAByUserId(verification.State.UserID)
	if err != nil {
		return nil, err
	}
	if err := VerifyTwoFactorCode(twoFA, code); err != nil {
		return nil, err
	}
	return CompleteLoginVerification(token, verification, VerificationMethodTwoFA, ip, userAgent)
}

// CompleteLoginVerification must only run after a concrete factor ceremony.
// Recheck the bound version and method while consuming the flow and creating the
// session or password setup grant atomically. The
// returned migration is non-nil when the flow's pending GitHub binding rewrite
// was written together with that authorization.
func CompleteLoginVerification(token string, verification *LoginVerification, method, ip, userAgent string) (*LoginVerificationResult, error) {
	if verification == nil || verification.Flow == nil || verification.State == nil {
		return nil, model.ErrAuthFlowInvalid
	}
	var migration *LegacyGitHubMigration
	validate := func(tx *gorm.DB, flow *model.AuthFlow, state *model.UserVerificationState) error {
		var payload loginFlowPayload
		if flow.Id != verification.Flow.Id || common.UnmarshalJsonStr(flow.Payload, &payload) != nil || payload != verification.payload {
			return model.ErrAuthFlowInvalid
		}
		if state.Status != common.UserStatusEnabled || state.AuthVersion != payload.AuthVersion {
			return model.ErrUserSessionInactive
		}
		if err := requireLoginVerificationMethod(state, method); err != nil {
			return err
		}
		if payload.PendingGitHubID == "" {
			return nil
		}
		// A binding that was relinked while the challenge was open is left as it
		// is and the login continues without the rewrite.
		written, err := model.MigrateLegacyGitHubBindingWithTx(tx, state.UserID, payload.PendingGitHubLegacyID, payload.PendingGitHubID)
		if err != nil {
			return err
		}
		if written {
			migration = &LegacyGitHubMigration{GitHubID: payload.PendingGitHubID, LegacyID: payload.PendingGitHubLegacyID}
		}
		return nil
	}
	provider, isOAuth := strings.CutPrefix(verification.payload.LoginMethod, "oauth:")
	if verification.payload.LoginMethod == "wechat" {
		provider, isOAuth = "wechat", true
	}
	if isOAuth && common.PasswordLoginEnabled && !verification.State.HasPassword {
		var challenge *OAuthPasswordSetupChallenge
		_, err := model.ConsumeAuthFlowWithAction(token, model.AuthFlowMatch{
			Purpose: model.AuthFlowPurposeLoginVerification, UserId: verification.State.UserID,
		}, func(tx *gorm.DB, flow *model.AuthFlow) error {
			state, err := model.GetUserVerificationStateWithTx(tx, flow.UserId)
			if err != nil {
				return err
			}
			if err := validate(tx, flow, state); err != nil {
				return err
			}
			if state.HasPassword {
				return model.ErrAccountPasswordState
			}
			var user model.User
			if err := tx.Select("id", "username", "email", "auth_version").First(&user, flow.UserId).Error; err != nil {
				return err
			}
			challenge, err = CreateOAuthPasswordSetupChallenge(tx, &user, provider, method)
			return err
		})
		if err != nil {
			return nil, err
		}
		return &LoginVerificationResult{PasswordSetup: challenge, Migration: migration}, nil
	}
	session, refreshSecret, err := newLoginSession(verification.State.UserID, verification.payload.AuthVersion, verification.payload.LoginMethod, ip, userAgent)
	if err != nil {
		return nil, err
	}
	if err := model.CreateUserSessionFromLoginFlow(token, session, validate); err != nil {
		return nil, err
	}
	bundle, err := issueAuthBundle(session, session.SID+"."+refreshSecret, true)
	if err != nil {
		_, _ = model.RevokeUserSession(session.UserID, session.SID, "token_issue_failed")
		return nil, err
	}
	return &LoginVerificationResult{Bundle: bundle, Migration: migration}, nil
}
