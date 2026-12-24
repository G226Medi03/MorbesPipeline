package solve

import (
	"context"

	source "github.com/G226Medi03/SourceEntity"
)

// QuestionInput is the exam question payload handed to the solve pipeline.
type QuestionInput struct {
	Problem     string
	Answer      string
	Explanation string
	// SkipExplain marks question-only extraction where Problem is supplied but
	// no answer/explanation exists. The explain node records an empty
	// explanation instead of calling the solver or duplicating Problem into
	// Explanation.
	SkipExplain bool
	SourceID    source.SourceId
}

// QuestionStore is the exam question port used by the solve pipeline.
type QuestionStore interface {
	GetQuestion(ctx context.Context, id int64) (QuestionInput, bool, error)
}

// DocumentInput is a non-exam document payload (for example a textbook OCR
// page) used by the graph extraction pipeline. It intentionally has no
// Answer/Explanation fields; text is supplied once as document content.
type DocumentInput struct {
	Text     string
	SourceID source.SourceId
}

// DocumentStore is the document port used by document-mode graph extraction.
type DocumentStore interface {
	GetDocument(ctx context.Context, id int64) (DocumentInput, bool, error)
}
