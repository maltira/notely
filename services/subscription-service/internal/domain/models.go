package domain

import "time"

type Subscription struct {
	UserID    string
	TargetID  string
	CreatedAt time.Time
}

type Stats struct {
	FollowersCount int64
	FollowingCount int64
}
