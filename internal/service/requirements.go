package service

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"workflow-automation/internal/domain"
)

type RequirementValidationError struct{ Message string }

func (e *RequirementValidationError) Error() string { return e.Message }

func validRequirementPriority(value string) bool {
	switch value {
	case "", "high", "normal", "low":
		return true
	default:
		return false
	}
}

func validateRequirement(input domain.RequirementInput) (domain.RequirementInput, error) {
	input.Title = strings.TrimSpace(input.Title)
	input.SourceURL = strings.TrimSpace(input.SourceURL)
	input.DingTalkURL = strings.TrimSpace(input.DingTalkURL)
	input.DingTalkProjectURL = strings.TrimSpace(input.DingTalkProjectURL)
	if input.Title == "" || strings.TrimSpace(input.Body) == "" {
		return input, &RequirementValidationError{"标题和需求正文均为必填项"}
	}
	if utf8.RuneCountInString(input.Title) > 200 || utf8.RuneCountInString(input.Body) > 50000 {
		return input, &RequirementValidationError{"标题最多 200 字，正文最多 50000 字"}
	}
	for _, field := range []struct{ label, value string }{
		{"原始需求文档链接", input.SourceURL}, {"钉钉任务链接", input.DingTalkURL}, {"钉钉项目链接", input.DingTalkProjectURL},
	} {
		if field.value == "" {
			continue
		}
		link, err := url.Parse(field.value)
		if err != nil || len(field.value) > 2048 || (link.Scheme != "http" && link.Scheme != "https") || link.Hostname() == "" || link.User != nil {
			return input, &RequirementValidationError{"请输入有效的 HTTP 或 HTTPS " + field.label}
		}
	}
	if !validRequirementPriority(input.Priority) {
		return input, &RequirementValidationError{"优先级可选高、普通、低"}
	}
	if input.DueDate != "" {
		date, err := time.Parse(domain.RequirementDeadlineLayout, input.DueDate)
		if err != nil {
			date, err = time.Parse(time.DateOnly, input.DueDate)
		}
		if err != nil || date.Year() < 1000 {
			return input, &RequirementValidationError{"请输入有效的截止日期和时间"}
		}
		input.DueDate = date.Format(domain.RequirementDeadlineLayout)
	}
	if len(input.BodyHTML) > 512<<10 {
		return input, &RequirementValidationError{"需求正文格式数据最多 512 KB"}
	}
	images, err := validateRequirementImages(input.Body, input.Images)
	input.Images = images
	return input, err
}

var requirementImageReference = regexp.MustCompile(`!\[[^\]\r\n]*\]\(requirement-image:([a-f0-9-]{36})\)`)

func validateRequirementImages(body string, images []domain.RequirementImage) ([]domain.RequirementImage, error) {
	if len(images) > 4 {
		return nil, &RequirementValidationError{"正文最多包含 4 张图片"}
	}
	byID := make(map[string]domain.RequirementImage, len(images))
	for _, image := range images {
		byID[image.ID] = image
	}
	var saved []domain.RequirementImage
	seen := make(map[string]bool, len(images))
	total := 0
	for _, match := range requirementImageReference.FindAllStringSubmatch(body, -1) {
		id := match[1]
		if seen[id] {
			continue
		}
		image := byID[id]
		dataURL := image.DataURL
		if dataURL == "" {
			return nil, &RequirementValidationError{"正文引用的图片不存在"}
		}
		seen[id] = true
		header, encoded, _ := strings.Cut(dataURL, ",")
		if len(encoded) > base64.StdEncoding.EncodedLen(5<<20) {
			return nil, &RequirementValidationError{"每张图片最大 5 MB"}
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		mime := http.DetectContentType(data)
		switch mime {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			return nil, &RequirementValidationError{"图片仅支持 PNG、JPEG、GIF 和 WebP"}
		}
		if err != nil || header != "data:"+mime+";base64" || len(data) > 5<<20 {
			return nil, &RequirementValidationError{"图片编码无效或超过 5 MB"}
		}
		total += len(data)
		if total > 10<<20 {
			return nil, &RequirementValidationError{"正文图片合计最多 10 MB"}
		}
		if image.Width < 0 || image.Width > 1600 {
			return nil, &RequirementValidationError{"图片显示宽度无效"}
		}
		saved = append(saved, image)
	}
	return saved, nil
}

func (w *Workflow) ListRequirements(ctx context.Context, filter domain.RequirementFilter) (domain.RequirementPage, error) {
	filter.Keyword = strings.TrimSpace(filter.Keyword)
	if filter.IterationID != "" && !validIterationID(filter.IterationID) {
		return domain.RequirementPage{}, &RequirementValidationError{"迭代 ID 无效"}
	}
	if (filter.Status != "" && filter.Status != "all" && filter.Status != "pending" && filter.Status != "converted") ||
		!validRequirementPriority(filter.Priority) || utf8.RuneCountInString(filter.Keyword) > 200 {
		return domain.RequirementPage{}, &RequirementValidationError{"筛选条件无效"}
	}
	return w.repo.ListRequirements(ctx, filter)
}

func (w *Workflow) GetRequirement(ctx context.Context, id string) (domain.Requirement, error) {
	return w.repo.GetRequirement(ctx, id)
}

func (w *Workflow) CreateRequirement(ctx context.Context, input domain.RequirementInput) (domain.Requirement, error) {
	input, err := validateRequirement(input)
	if err != nil {
		return domain.Requirement{}, err
	}
	if input.IterationID != "" && !validIterationID(input.IterationID) {
		return domain.Requirement{}, &RequirementValidationError{"迭代 ID 无效"}
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	item := domain.Requirement{RequirementInput: input, ID: uuid.NewString(), CreatedAt: now, UpdatedAt: now}
	return item, w.repo.CreateRequirement(ctx, item)
}

func (w *Workflow) UpdateRequirement(ctx context.Context, id string, input domain.RequirementInput) error {
	input, err := validateRequirement(input)
	if err != nil {
		return err
	}
	if input.UpdateIteration && input.IterationID != "" && !validIterationID(input.IterationID) {
		return &RequirementValidationError{"迭代 ID 无效"}
	}
	return w.repo.UpdateRequirement(ctx, id, input)
}

func (w *Workflow) DeleteRequirement(ctx context.Context, id string) error {
	return w.repo.DeleteRequirement(ctx, id)
}

func isRequirementConflict(err error) bool {
	var converted *domain.RequirementConverted
	return errors.As(err, &converted) || errors.Is(err, domain.ErrRequirementNotFound)
}
