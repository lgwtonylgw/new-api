package controller

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupAccountEmailTest(t *testing.T) *securityMailbox {
	t.Helper()
	existing, _ := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", existing.Id).Update("email", "taken@example.com").Error)
	mailbox := newSecurityMailbox(t)
	register, passwordRegister := common.RegisterEnabled, common.PasswordRegisterEnabled
	verification, passwordLogin := common.EmailVerificationEnabled, common.PasswordLoginEnabled
	common.RegisterEnabled, common.PasswordRegisterEnabled = true, true
	common.EmailVerificationEnabled, common.PasswordLoginEnabled = true, true
	t.Cleanup(func() {
		waitAccountEmails(t)
		common.RegisterEnabled, common.PasswordRegisterEnabled = register, passwordRegister
		common.EmailVerificationEnabled, common.PasswordLoginEnabled = verification, passwordLogin
	})
	return mailbox
}

func waitAccountEmails(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, WaitForAccountEmails(ctx))
}

func requestAccountEmail(path, email string, handler gin.HandlerFunc) string {
	response := securityEnrollmentRequest(http.MethodGet, path+"?email="+url.QueryEscape(email), "", "", service.AuthIdentity{}, handler)
	return response.Body.String()
}

func sentTo(mailbox *securityMailbox) []string {
	mailbox.mutex.Lock()
	defer mailbox.mutex.Unlock()
	receivers := make([]string, 0, len(mailbox.mail))
	for receiver := range mailbox.mail {
		receivers = append(receivers, receiver)
	}
	return receivers
}

func TestAccountEmailResponsesDoNotRevealRegistration(t *testing.T) {
	for _, tc := range []struct {
		name     string
		path     string
		handler  gin.HandlerFunc
		receiver string
	}{
		{"registration", "/api/verification", SendEmailVerification, "free@example.com"},
		{"password reset", "/api/reset_password", SendPasswordResetEmail, "taken@example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mailbox := setupAccountEmailTest(t)
			taken := requestAccountEmail(tc.path, "taken@example.com", tc.handler)
			free := requestAccountEmail(tc.path, "free@example.com", tc.handler)
			assert.Contains(t, taken, `"success":true`)
			assert.Equal(t, taken, free)
			waitAccountEmails(t)
			assert.Equal(t, []string{tc.receiver}, sentTo(mailbox))
		})
	}
}

func TestAccountEmailDeliveryFailureStaysPrivate(t *testing.T) {
	setupAccountEmailTest(t)
	common.SMTPPort = 1 // Nothing listens here.
	for _, email := range []string{"taken@example.com", "free@example.com"} {
		assert.JSONEq(t, `{"success":true,"message":""}`, requestAccountEmail("/api/verification", email, SendEmailVerification))
		assert.JSONEq(t, `{"success":true,"message":""}`, requestAccountEmail("/api/reset_password", email, SendPasswordResetEmail))
	}
}

func TestAccountEmailsFollowAuthSettings(t *testing.T) {
	mailbox := setupAccountEmailTest(t)
	for _, tc := range []struct {
		name    string
		setting *bool
		path    string
		handler gin.HandlerFunc
	}{
		{"registration off", &common.RegisterEnabled, "/api/verification", SendEmailVerification},
		{"password registration off", &common.PasswordRegisterEnabled, "/api/verification", SendEmailVerification},
		{"email verification off", &common.EmailVerificationEnabled, "/api/verification", SendEmailVerification},
		{"password login off", &common.PasswordLoginEnabled, "/api/reset_password", SendPasswordResetEmail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			*tc.setting = false
			defer func() { *tc.setting = true }()
			for _, email := range []string{"taken@example.com", "free@example.com"} {
				assert.Contains(t, requestAccountEmail(tc.path, email, tc.handler), `"success":false`)
			}
		})
	}
	waitAccountEmails(t)
	assert.Empty(t, sentTo(mailbox))

	// A link issued before password login was switched off must not work either.
	const code = "reset-code"
	require.NoError(t, common.RegisterVerificationCodeWithKey("taken@example.com", code, common.PasswordResetPurpose))
	common.PasswordLoginEnabled = false
	response := securityEnrollmentRequest(http.MethodPost, "/api/user/reset", `{"email":"taken@example.com","token":"`+code+`"}`, "", service.AuthIdentity{}, ResetPassword)
	assert.Contains(t, response.Body.String(), `"success":false`)
	assert.True(t, common.VerifyCodeWithKey("taken@example.com", code, common.PasswordResetPurpose), "a refused reset leaves the code unused")
}

func TestAccountEmailBacklogIsBounded(t *testing.T) {
	mailbox := setupAccountEmailTest(t)
	require.NoError(t, accountEmailSlots.Acquire(context.Background(), maxAccountEmails))
	body := requestAccountEmail("/api/verification", "free@example.com", SendEmailVerification)
	accountEmailSlots.Release(maxAccountEmails)
	assert.Contains(t, body, `"success":false`)
	assert.Empty(t, sentTo(mailbox))
}
