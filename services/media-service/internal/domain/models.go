package domain

import "time"

type Purpose string

const (
	PurposeAvatar      Purpose = "avatar"
	PurposePublication Purpose = "publication"
)

type Status string

const (
	StatusPending  Status = "pending"
	StatusAttached Status = "attached"
	StatusDeleting Status = "deleting"
)

type MediaFile struct {
	ID        string
	OwnerID   string
	Bucket    string
	ObjectKey string
	URL       string
	Purpose   Purpose
	MimeType  string
	SizeBytes int64
	Status    Status
	EntityID  *string
	CreatedAt time.Time
}
