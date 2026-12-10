package domain

import "time"

type DashboardItem struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	DueDate   string    `json:"dueDate,omitempty"`
	Status    string    `json:"status"`
	Archived  bool      `json:"archived,omitempty"`
}

type DashboardRequirements struct {
	Total     int `json:"total"`
	New       int `json:"new"`
	Pending   int `json:"pending"`
	Converted int `json:"converted"`
	Overdue   int `json:"overdue"`
}

type DashboardTasks struct {
	Total    int `json:"total"`
	New      int `json:"new"`
	Waiting  int `json:"waiting"`
	Failed   int `json:"failed"`
	Archived int `json:"archived"`
}

type DashboardDay struct {
	Date         string `json:"date"`
	Requirements int    `json:"requirements"`
	Tasks        int    `json:"tasks"`
}

type DashboardSummary struct {
	Requirements       DashboardRequirements `json:"requirements"`
	Tasks              DashboardTasks        `json:"tasks"`
	RecentRequirements []DashboardItem       `json:"recentRequirements"`
	RecentTasks        []DashboardItem       `json:"recentTasks"`
	Overdue            []DashboardItem       `json:"overdue"`
	Waiting            []DashboardItem       `json:"waiting"`
	Failed             []DashboardItem       `json:"failed"`
	CreationTrend      []DashboardDay        `json:"creationTrend"`
	AsOf               time.Time             `json:"asOf"`
}
