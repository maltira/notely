package domain

import "time"

type NotificationType string

const (
	TypeNewSubscriber        NotificationType = "new_subscriber"
	TypeNewPublication       NotificationType = "new_publication"
	TypePublicationFavorited NotificationType = "publication_favorited"
)

type Notification struct {
	ID          string
	EventID     string
	RecipientID string
	ActorID     string
	Type        NotificationType
	EntityID    string
	PayloadJSON []byte
	IsRead      bool
	CreatedAt   time.Time
}

type Preferences struct {
	UserID                 string
	OnNewSubscriber        bool
	OnNewPublication       bool
	OnPublicationFavorited bool
	SoundEnabled           bool
	UpdatedAt              time.Time
}

func DefaultPreferences(userID string) Preferences {
	return Preferences{
		UserID:                 userID,
		OnNewSubscriber:        true,
		OnNewPublication:       true,
		OnPublicationFavorited: true,
		SoundEnabled:           true,
	}
}

type PreferencesPatch struct {
	OnNewSubscriber        *bool
	OnNewPublication       *bool
	OnPublicationFavorited *bool
	SoundEnabled           *bool
}
