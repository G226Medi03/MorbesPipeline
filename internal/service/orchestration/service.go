package orchestration

import (
	"context"
	"errors"

	morbesllm "github.com/G226Medi03/MorbesLLMService"
	"github.com/G226Medi03/MorbesPipeline/internal/entity/solve"
	pllm "github.com/G226Medi03/MorbesPipeline/internal/service/llm"
	store "github.com/G226Medi03/MorbesPipeline/internal/service/store"
	core "github.com/G226Medi03/PipeLineCore"
	sourceentity "github.com/G226Medi03/SourceEntity"
	cllmcall "github.com/G226Medi03/llm-client/call"
)

type Dependencies struct {
	Store *store.StoreContainer
	LLM   *morbesllm.Service

	Solver     *cllmcall.Client
	ExtractLLM *cllmcall.Client

	QuestionStore QuestionStore
	DocumentStore DocumentStore
}

type Service struct {
	ctx            context.Context
	store          *store.StoreContainer
	llm            *morbesllm.Service
	llmExtraction  *morbesllm.ExtractionRunner
	question_store QuestionStore
	document_store DocumentStore

	replay_live        *cllmcall.Client
	replay_live_stages map[string]bool
	cache_mode         core.CacheMode
}

type extractionCallRecorder struct {
	service *Service
}

func (recorder extractionCallRecorder) RecordExtractionCall(call morbesllm.ExtractionCall) error {
	recorder.service.record_call(LLMCallInput{
		CaseID:        solve.CaseID(call.CaseID),
		Seq:           call.Seq,
		Stage:         call.Stage,
		Role:          call.Role,
		Model:         call.Model,
		PromptVersion: call.PromptVersion,
		Prompt:        call.Prompt,
		RawOutput:     call.RawOutput,
		ParsedOutput:  marshal_json(call.ParsedOutput),
		SourceID:      call.SourceID,
		RespID:        call.RespID,
		State:         call.State,
		Error:         call.Error,
		DurationMS:    call.DurationMS,
	})
	return nil
}

func (self *Service) SetReplayLive(live *cllmcall.Client, stages map[string]bool) {
	self.replay_live = live
	self.replay_live_stages = stages
}

func New_Service(ctx context.Context, deps Dependencies) (*Service, error) {
	if deps.Store == nil {
		return nil, errors.New("store is required")
	}
	if deps.QuestionStore == nil && deps.DocumentStore == nil {
		return nil, errors.New("question store or document store is required")
	}
	llmService := deps.LLM
	if llmService == nil {
		if deps.Solver == nil && deps.ExtractLLM == nil {
			return nil, errors.New("LLM service or client is required")
		}
		extract := deps.ExtractLLM
		if extract == nil {
			extract = deps.Solver
		}
		created, err := morbesllm.New(
			deps.Solver,
			extract,
			deps.Store,
			deps.Store,
			pllm.Logger{},
		)
		if err != nil {
			return nil, err
		}
		llmService = created
	}
	service := &Service{
		ctx:            ctx,
		store:          deps.Store,
		llm:            llmService,
		question_store: deps.QuestionStore,
		document_store: deps.DocumentStore,
	}
	service.llmExtraction = morbesllm.NewExtractionRunner(llmService, extractionCallRecorder{service: service})
	return service, nil
}

func (self *Service) set_stage(id solve.CaseID, stage string) error {
	if err := self.store.SetStage(id, stage); err != nil {
		_ = self.store.SetFailed(id, err)
		return err
	}
	return nil
}

func (self *Service) explain(ctx context.Context, problem, answer string) (*morbesllm.ExplainResult, error) {
	return self.llm.ExplainResult(ctx, problem, answer, sourceentity.SourceId{}, self.cache_mode)
}
