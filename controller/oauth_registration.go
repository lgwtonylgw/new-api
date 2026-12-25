package controller

import (
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"gorm.io/gorm"
)

const oauthRegistrationPurpose = "oauth_registration"

// createOAuthUserWithTx serializes new registrations for the same identity and
// rejects any attempt to overwrite an existing account.
func createOAuthUserWithTx(tx *gorm.DB, provider oauth.Provider, subject string, user *model.User) error {
	if user.Id != 0 || subject == "" {
		return model.ErrAuthFlowInvalid
	}
	column := "wechat_id"
	if provider != nil {
		column = provider.ProviderUserIDColumn()
	}
	var count int64
	var query *gorm.DB
	if custom, ok := provider.(*oauth.GenericOAuthProvider); ok {
		column = "custom:" + strconv.Itoa(custom.GetProviderId())
		query = tx.Model(&model.UserOAuthBinding{}).Where("provider_id = ? AND provider_user_id = ?", custom.GetProviderId(), subject)
	} else {
		// The column comes from a registered server-side provider, never a request.
		query = tx.Unscoped().Model(&model.User{}).Where(column+" = ?", subject)
	}
	// The stable assertion claim also covers concurrent registrations for
	// the same subject, including providers whose users column is not unique.
	if err := model.ClaimExternalAuthAssertionWithTx(tx, oauthRegistrationPurpose, column+":"+subject, time.Now().Add(oauthAuthFlowTTL)); err != nil {
		return err
	}
	if err := query.Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return model.ErrAuthFlowInvalid
	}
	if provider == nil {
		user.WeChatId = subject
	} else {
		provider.SetProviderUserID(user, subject)
	}
	if err := user.InsertWithTx(tx, user.InviterId); err != nil {
		return err
	}
	if custom, ok := provider.(*oauth.GenericOAuthProvider); ok {
		return model.CreateUserOAuthBindingWithTx(tx, &model.UserOAuthBinding{
			UserId: user.Id, ProviderId: custom.GetProviderId(), ProviderUserId: subject,
		})
	}
	if column == "telegram_id" {
		return model.ClaimExternalIdentityWithTx(tx, model.ExternalIdentityProviderTelegram, subject, user.Id)
	}
	return nil
}
