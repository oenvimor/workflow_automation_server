package service

import (
	"testing"

	"workflow-automation/internal/domain"
)

func TestRequirementInputPreservesMultilineBody(t *testing.T) {
	input := domain.RequirementInput{
		Title: "  增加入口  ", Body: "第一行\n\n第二行\n", SourceURL: " https://example.test/request ",
		Priority: "normal", DueDate: "2026-12-31",
	}
	got, err := validateRequirement(input)
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != input.Body || got.Title != "增加入口" || got.SourceURL != "https://example.test/request" {
		t.Fatalf("unexpected normalized requirement: %+v", got)
	}
}

func TestRequirementInputRejectsInvalidFields(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*domain.RequirementInput)
	}{
		{"empty body", func(input *domain.RequirementInput) { input.Body = " \n " }},
		{"unsafe URL", func(input *domain.RequirementInput) { input.SourceURL = "javascript:alert(1)" }},
		{"invalid priority", func(input *domain.RequirementInput) { input.Priority = "urgent" }},
		{"invalid date", func(input *domain.RequirementInput) { input.DueDate = "2026-02-30" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := domain.RequirementInput{Title: "标题", Body: "正文"}
			test.change(&input)
			if _, err := validateRequirement(input); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestRequirementContentKeepsImagesReferencedInTables(t *testing.T) {
	const id = "5e26526e-c314-42ac-b7f4-f2d01580e87f"
	const png = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+j3VwAAAAASUVORK5CYII="
	ref := "![图片](requirement-image:" + id + ")"
	input := domain.RequirementInput{
		Title: "含图需求", Body: "| 图一 | 图二 |\n| --- | --- |\n| " + ref + " | " + ref + " |",
		SourceURL: "https://example.test/doc", DingTalkURL: "https://example.test/task", DueDate: "2026-12-15T13:42",
		Images: []domain.RequirementImage{{ID: id, DataURL: png}, {ID: "unused", DataURL: png}},
	}
	got, err := validateRequirement(input)
	if err != nil || got.Body != input.Body || got.DueDate != input.DueDate ||
		len(got.Images) != 1 || got.Images[0] != input.Images[0] {
		t.Fatalf("unexpected requirement content: %+v, %v", got, err)
	}
	input.Images[0].DataURL = ""
	if _, err := validateRequirement(input); err == nil {
		t.Fatal("expected missing referenced image to be rejected")
	}
}
