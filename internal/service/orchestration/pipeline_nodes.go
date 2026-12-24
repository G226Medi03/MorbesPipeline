package orchestration

import (
	"context"
	"fmt"
	"strings"

	solvedomain "github.com/G226Medi03/MorbesPipeline/internal/entity/solve"
	core "github.com/G226Medi03/PipeLineCore"
)

const (
	solveStateSlot = "solve_state"
	solveFromSlot  = "solve_from_node"
	solveIDSlot    = "solve_case_id"
	solveLoadNode  = core.NodeName("CaseLoadNode")
	explainNode    = core.NodeName("CaseExplainNode")
	extractionNode = core.NodeName("LLMCaseExtractionNode")
	resolveNode    = core.NodeName("DraftResolveNode")
	causeNode      = core.NodeName("GraphCauseTraceNode")
)

func (self *Service) runPipelineNodes(ctx context.Context, id solvedomain.CaseID, fromNode string) error {
	pipeline := newSolveNodePipeline(self)
	state := core.NewState()
	state.Set(solveIDSlot, id)
	state.Set(solveFromSlot, fromNode)
	start := nodeForStage(fromNode)
	if start == "" {
		return pipeline.Run(ctx, state)
	}
	replayPipeline, err := replayPipelineNodes(pipeline, start)
	if err != nil {
		return err
	}
	return replayPipeline.Run(ctx, state)
}

// replayPipelineNodes keeps the prepare node so case/prompt/state slots are
// initialized before a partial replay starts.
func replayPipelineNodes(pipeline core.Pipeline, start core.NodeName) (core.Pipeline, error) {
	startIndex := -1
	for index, node := range pipeline.Nodes {
		if node.Name == start {
			startIndex = index
			break
		}
	}
	if startIndex < 0 {
		return core.Pipeline{}, fmt.Errorf("pipeline %q has no node %q", pipeline.Name, start)
	}
	if startIndex == 0 {
		return pipeline, nil
	}
	nodes := make([]core.Node, 0, 1+len(pipeline.Nodes)-startIndex)
	nodes = append(nodes, pipeline.Nodes[0])
	nodes = append(nodes, pipeline.Nodes[startIndex:]...)
	return core.Pipeline{Name: pipeline.Name, Nodes: nodes}, nil
}

func newSolveNodePipeline(runtime *Service) core.Pipeline {
	return core.Pipeline{
		Name: "SolvePipeline",
		Nodes: []core.Node{
			core.NewNode(solveLoadNode, "prepare", core.KindPrepare, core.CacheInherit, runtime.caseLoadNode, false),
			core.NewNode(explainNode, NodeExplain, core.KindLLM, core.CacheInherit, runtime.caseExplainNode, false),
			core.NewNode(extractionNode, NodeCaseExtraction, core.KindLLM, core.CacheInherit, runtime.caseExtractionNode, false),
			core.NewNode(resolveNode, NodeResolve, core.KindResolve, core.CacheInherit, runtime.caseResolveNode, false),
			core.NewNode(causeNode, NodeCause, core.KindGraph, core.CacheInherit, runtime.caseCauseNode, false),
		},
	}
}

func nodeForStage(stage string) core.NodeName {
	switch solvedomain.Stage(stage) {
	case "":
		return ""
	case solvedomain.StageExplain:
		return explainNode
	case solvedomain.StageCaseExtraction:
		return extractionNode
	case solvedomain.StageResolve:
		return resolveNode
	case solvedomain.StageCause:
		return causeNode
	default:
		return core.NodeName(stage)
	}
}

func solveState(state *core.State) (*pipelineState, solvedomain.CaseID, string, error) {
	raw, ok := state.Get(solveStateSlot)
	if !ok {
		return nil, "", "", fmt.Errorf("solve state가 없습니다")
	}
	solve, ok := raw.(*pipelineState)
	if !ok {
		return nil, "", "", fmt.Errorf("solve state 타입이 올바르지 않습니다: %T", raw)
	}
	idRaw, _ := state.Get(solveIDSlot)
	id, _ := idRaw.(solvedomain.CaseID)
	fromRaw, _ := state.Get(solveFromSlot)
	from, _ := fromRaw.(string)
	return solve, id, from, nil
}

func (self *Service) caseLoadNode(ctx context.Context, state *core.State) error {
	id, _ := state.Get(solveIDSlot)
	caseID, _ := id.(solvedomain.CaseID)
	fromRaw, _ := state.Get(solveFromSlot)
	fromNode, _ := fromRaw.(string)

	item, found, err := self.store.Get(caseID)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("solve case 를 찾지 못했습니다: %s", caseID)
	}
	documentOnly := false
	skipExplain := false
	if self.document_store != nil && item.ExamQuestionID > 0 {
		document, documentFound, documentErr := self.document_store.GetDocument(ctx, item.ExamQuestionID)
		if documentErr != nil {
			return documentErr
		}
		if !documentFound {
			return fmt.Errorf("textbook document 을 찾지 못했습니다: %d", item.ExamQuestionID)
		}
		item.Problem = document.Text
		item.Answer = ""
		item.Explanation = ""
		if document.SourceID.ToI64() > 0 {
			item.SourceID = document.SourceID
		}
		documentOnly = true
	} else if item.ExamQuestionID > 0 {
		question, questionFound, questionErr := self.question_store.GetQuestion(ctx, item.ExamQuestionID)
		if questionErr != nil {
			return questionErr
		}
		if !questionFound {
			return fmt.Errorf("exam question 을 찾지 못했습니다: %d", item.ExamQuestionID)
		}
		item.Problem = question.Problem
		item.Answer = question.Answer
		item.Explanation = question.Explanation
		skipExplain = question.SkipExplain
	}
	prompts, err := self.load_prompts()
	if err != nil {
		_ = self.store.SetFailed(caseID, err)
		return err
	}
	if fromNode == "" {
		if err := self.store.ResetSteps(caseID); err != nil {
			return err
		}
	} else {
		if !solvedomain.IsStage(fromNode) {
			return fmt.Errorf("알 수 없는 resume node 입니다: %s", fromNode)
		}
		if err := self.store.MarkDownstreamStale(caseID, fromNode); err != nil {
			return err
		}
	}
	if err := self.store.SetRunning(caseID); err != nil {
		return err
	}
	state.Set(solveStateSlot, &pipelineState{Case: item, DocumentOnly: documentOnly, SkipExplain: skipExplain, Prompts: prompts})
	return nil
}

func (self *Service) caseExplainNode(ctx context.Context, state *core.State) error {
	solve, id, fromNode, err := solveState(state)
	if err != nil {
		return err
	}
	if fromNode != "" && StepSeq(fromNode) > StepSeq(NodeExplain) {
		return self.load_explain(id, solve)
	}
	if solve.DocumentOnly || solve.SkipExplain {
		if err := self.record_provided_explanation(id, solve); err != nil {
			_ = self.store.SetFailed(id, err)
			return err
		}
		return nil
	}
	if strings.TrimSpace(solve.Case.Explanation) != "" {
		if err := self.record_provided_explanation(id, solve); err != nil {
			_ = self.store.SetFailed(id, err)
			return err
		}
		return nil
	}
	if err := self.run_explain_node(ctx, id, solve); err != nil {
		_ = self.store.SetFailed(id, err)
		return err
	}
	return nil
}

func (self *Service) caseExtractionNode(ctx context.Context, state *core.State) error {
	solve, id, fromNode, err := solveState(state)
	if err != nil {
		return err
	}
	if fromNode != "" && StepSeq(fromNode) > StepSeq(NodeCaseExtraction) {
		return self.load_case_extraction(id, solve)
	}
	if err := self.run_case_extraction_node(ctx, id, solve); err != nil {
		_ = self.store.SetFailed(id, err)
		return err
	}
	return nil
}

func (self *Service) caseResolveNode(ctx context.Context, state *core.State) error {
	solve, id, fromNode, err := solveState(state)
	if err != nil {
		return err
	}
	if fromNode != "" && StepSeq(fromNode) > StepSeq(NodeResolve) {
		return self.load_resolve(id, solve)
	}
	if err := self.run_resolve_node(ctx, id, solve); err != nil {
		_ = self.store.SetFailed(id, err)
		return err
	}
	return nil
}

func (self *Service) caseCauseNode(ctx context.Context, state *core.State) error {
	solve, id, fromNode, err := solveState(state)
	if err != nil {
		return err
	}
	if fromNode != "" && StepSeq(fromNode) > StepSeq(NodeCause) {
		return self.load_cause(id, solve)
	}
	if err := self.run_cause_node(ctx, id, solve); err != nil {
		_ = self.store.SetFailed(id, err)
		return err
	}
	return nil
}
