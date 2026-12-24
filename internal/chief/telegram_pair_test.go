package chief

import (
	"errors"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestTelegramPairingRetriesAfterPersistenceFailure(t *testing.T) {
	attempts := 0
	platform := NewTelegramPlatform(TelegramConfig{}, t.TempDir(), nil, func(string, int64, string, string) error {
		attempts++
		if attempts == 1 {
			return errors.New("cannot save settings")
		}
		return nil
	})
	token := platform.Status().PairingToken
	message := &models.Message{From: &models.User{ID: 42}, Chat: models.Chat{ID: 7}, Text: "/start " + token}
	platform.onMessage(t.Context(), message)
	if attempts != 1 || platform.Status().PairingToken != token {
		t.Fatal("failed pairing must remain retryable")
	}
	platform.onMessage(t.Context(), message)
	if attempts != 2 || platform.Status().PairingToken != "" {
		t.Fatal("successful retry must complete pairing")
	}
}
