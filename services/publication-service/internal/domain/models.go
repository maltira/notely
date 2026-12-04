package domain

import "time"

type Category struct {
	ID                string
	Name              string
	PublicationsCount int64
}

type CategoryGroup struct {
	Letter     string
	Categories []Category
}

type PublicationCategory struct {
	CategoryID   string
	Name         string
	DisplayOrder int32
}

type Publication struct {
	ID             string
	UserID         string
	Title          string
	ContentJSON    []byte
	PlainText      string
	IsDraft        bool
	FavoritesCount int64
	MediaIDs       []string
	Categories     []PublicationCategory
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type ListFilter struct {
	Page         int
	Limit        int
	Search       string
	CategoryID   string
	CategoryName string
}

type UpdatePatch struct {
	Title             *string
	ContentJSON       []byte
	PlainText         *string
	IsDraft           *bool
	ReplaceCategories bool
	Categories        []string
	ReplaceMedia      bool
	MediaIDs          []string
	Validate          func(wasDraft bool, next Publication) error
}
