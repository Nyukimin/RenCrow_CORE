package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/boardcommunication"
	meetingapp "github.com/Nyukimin/RenCrow_CORE/internal/application/taskmeeting"
	domainscheduler "github.com/Nyukimin/RenCrow_CORE/internal/domain/scheduler"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
	workstreampersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/workstream"
)

// The immutable Workstream transcript remains the source. BOARD owns its
// derived topic and permanent idempotency receipts; no second outbox is needed.
type runtimeTaskMeetingMinutesPublisher interface {
	Publish(context.Context, domainmeeting.BoardPublication, workstreampersistence.TaskMeetingMinutesTranscript) error
}

type runtimeTaskMeetingBookMinutesPublisher interface {
	PublishBook(context.Context, domainmeeting.BoardPublication, workstreampersistence.TaskMeetingMinutesTranscript, runtimeTaskMeetingBookBoardTarget) error
}

type runtimeTaskMeetingBookBoardTarget struct {
	ThreadID      string
	ChannelID     string
	Title         string
	FacilitatorID string
}

type taskMeetingBoardClient interface {
	PrepareSend(boardcommunication.SendRequest) (boardcommunication.PreparedSend, error)
	SendPrepared(context.Context, boardcommunication.PreparedSend) (boardcommunication.SendReceipt, error)
	ReadThread(context.Context, string, boardcommunication.PageRequest) (boardcommunication.ThreadPage, error)
}

type runtimeTaskMeetingBoardPublisher struct{ client taskMeetingBoardClient }

func (e *runtimeTaskMeetingOccurrenceExecutor) publishTaskMeetingMinutes(ctx context.Context, snapshot runtimeTaskMeetingOccurrenceSnapshot, meeting domainmeeting.Meeting) error {
	if e.deps == nil || e.deps.taskCenterUserID != snapshot.Declaration.OwnerUserID || meeting.Key != snapshot.Key {
		return eventstore.ErrTaskMeetingForbidden
	}
	var bookTarget *runtimeTaskMeetingBookBoardTarget
	if snapshot.Manual != nil && snapshot.Manual.RosterID == "book_club_4" {
		bookTarget = &runtimeTaskMeetingBookBoardTarget{ThreadID: snapshot.Manual.BoardThreadID, ChannelID: snapshot.Manual.BoardChannelID,
			Title: snapshot.Manual.BookTitle, FacilitatorID: snapshot.Manual.FacilitatorID}
		if !validRuntimeTaskMeetingBookBoardTarget(*bookTarget) || bookTarget.FacilitatorID != snapshot.Declaration.CoordinatorActorID {
			return eventstore.ErrTaskMeetingForbidden
		}
	}
	var route *domainmeeting.BoardPublication
	if configuredRoute := snapshot.Declaration.BoardPublication; configuredRoute != nil {
		configuredCopy := *configuredRoute
		configuredCopy.Recipients = append([]string{}, configuredRoute.Recipients...)
		route = &configuredCopy
	}
	if route == nil && bookTarget != nil {
		route = &domainmeeting.BoardPublication{ChannelID: bookTarget.ChannelID, Recipients: []string{}}
	}
	if bookTarget != nil {
		route.ChannelID = bookTarget.ChannelID
		route.Recipients = []string{}
	}
	if route == nil {
		return nil
	}
	store, ok := e.deps.workstreamStore.(*workstreampersistence.SQLiteStore)
	if !ok || store == nil {
		return meetingapp.ErrUnavailable
	}
	ref, found, err := store.FindTerminalTaskMeetingMinutes(ctx, snapshot.Declaration.OwnerUserID, meeting.Key, meeting.TranscriptRequestID, meeting.Guard(), func(authCtx context.Context, owner string, key domainmeeting.OccurrenceKey, requested string, guard domainmeeting.Guard, actual *workstreampersistence.TaskMeetingMinutesReference) error {
		if owner != snapshot.Declaration.OwnerUserID || key != snapshot.Key || requested != meeting.TranscriptRequestID || guard != meeting.Guard() {
			return eventstore.ErrTaskMeetingForbidden
		}
		if actual != nil && (actual.ConfigSHA256 != snapshot.Registration.ConfigSHA256 || actual.RegistrationEvidenceID != snapshot.Registration.RegistrationEvidenceID || !sameRuntimeStringSlice(actual.Audience, snapshot.Declaration.Audience)) {
			return eventstore.ErrTaskMeetingForbidden
		}
		return authCtx.Err()
	})
	if err != nil || !found {
		return fmt.Errorf("meeting BOARD minutes unavailable: %w", errors.Join(err, meetingapp.ErrUnavailable))
	}
	artifact, err := store.ReadTaskMeetingMinutes(ctx, ref, func(authCtx context.Context, actual workstreampersistence.TaskMeetingMinutesReference) error {
		if actual.OwnerUserID != snapshot.Declaration.OwnerUserID || actual.OccurrenceKey != snapshot.Key.String() ||
			actual.ConfigSHA256 != snapshot.Registration.ConfigSHA256 || actual.RegistrationEvidenceID != snapshot.Registration.RegistrationEvidenceID ||
			!sameRuntimeStringSlice(actual.Audience, snapshot.Declaration.Audience) {
			return eventstore.ErrTaskMeetingForbidden
		}
		return authCtx.Err()
	})
	if err != nil {
		return err
	}
	publisher := e.minutesPublisher
	if publisher == nil || bookTarget != nil {
		publisherActorID := snapshot.Declaration.CoordinatorActorID
		if bookTarget != nil {
			publisherActorID = bookTarget.FacilitatorID
		}
		boot := e.deps.boardCommunicationActorBoots[publisherActorID]
		composition := boot.currentComposition()
		if composition == nil || composition.boardClient == nil || composition.deps.Pin.OwnerID != snapshot.Declaration.OwnerUserID ||
			!containsTaskMeetingBoardChannel(composition.deps.AllowedChannelIDs, route.ChannelID) ||
			bookTarget == nil && composition.deps.Pin.PrincipalID != route.SenderPrincipalID {
			return fmt.Errorf("meeting BOARD publication is pending: %w", meetingapp.ErrUnavailable)
		}
		if bookTarget != nil {
			route.SenderPrincipalID = composition.deps.Pin.PrincipalID
		}
		publisher = runtimeTaskMeetingBoardPublisher{client: composition.boardClient}
	}
	if err := route.Validate(); err != nil {
		return err
	}
	if bookTarget != nil {
		bookPublisher, ok := publisher.(runtimeTaskMeetingBookMinutesPublisher)
		if !ok || bookPublisher == nil {
			return fmt.Errorf("meeting BOARD book publication is pending: %w", meetingapp.ErrUnavailable)
		}
		if err := bookPublisher.PublishBook(ctx, *route, artifact.Transcript, *bookTarget); err != nil {
			return fmt.Errorf("publish book meeting minutes to BOARD: %w", err)
		}
		return nil
	}
	if err := publisher.Publish(ctx, *route, artifact.Transcript); err != nil {
		return fmt.Errorf("publish meeting minutes to BOARD: %w", err)
	}
	return nil
}

func containsTaskMeetingBoardChannel(channels []string, requested string) bool {
	for _, channel := range channels {
		if channel == requested {
			return true
		}
	}
	return false
}

func (p runtimeTaskMeetingBoardPublisher) Publish(ctx context.Context, route domainmeeting.BoardPublication, transcript workstreampersistence.TaskMeetingMinutesTranscript) error {
	return p.publish(ctx, route, transcript, nil)
}

func (p runtimeTaskMeetingBoardPublisher) PublishBook(ctx context.Context, route domainmeeting.BoardPublication, transcript workstreampersistence.TaskMeetingMinutesTranscript, target runtimeTaskMeetingBookBoardTarget) error {
	return p.publish(ctx, route, transcript, &target)
}

func (p runtimeTaskMeetingBoardPublisher) publish(ctx context.Context, route domainmeeting.BoardPublication, transcript workstreampersistence.TaskMeetingMinutesTranscript, bookTarget *runtimeTaskMeetingBookBoardTarget) error {
	if ctx == nil || p.client == nil || route.Validate() != nil || transcript.OccurrenceKey.Validate() != nil || transcript.OwnerUserID == "" {
		return meetingapp.ErrUnavailable
	}
	if bookTarget != nil {
		if !validRuntimeTaskMeetingBookBoardTarget(*bookTarget) || bookTarget.FacilitatorID != transcript.CoordinatorActorID || route.ChannelID != bookTarget.ChannelID {
			return boardcommunication.ErrInvalidRequest
		}
		page, err := p.client.ReadThread(ctx, bookTarget.ThreadID, boardcommunication.PageRequest{Limit: 1})
		if err != nil {
			return err
		}
		if page.Thread.ID != bookTarget.ThreadID || page.Thread.Space != bookTarget.ChannelID || page.Thread.Title != bookTarget.Title {
			return boardcommunication.ErrProtocol
		}
	}
	var title string
	var chunks []string
	var err error
	if bookTarget != nil {
		title, chunks, err = renderTaskMeetingBookBoardMinutes(transcript, bookTarget.Title, bookTarget.FacilitatorID)
		if err != nil {
			return err
		}
	} else {
		title, chunks, err = renderTaskMeetingBoardMinutes(transcript)
		if err != nil {
			return err
		}
	}
	stored := make(map[string]string, len(chunks))
	orderedIDs := make([]string, 0, len(chunks))
	threadID := ""
	if bookTarget != nil {
		threadID = bookTarget.ThreadID
	}
	for index, body := range chunks {
		request := boardcommunication.SendRequest{ChannelID: route.ChannelID, ThreadID: threadID, Body: body,
			Recipients: append([]string{}, route.Recipients...), IdempotencyKey: taskMeetingBoardMessageKey(transcript.OwnerUserID, transcript.OccurrenceKey, index)}
		if index == 0 && threadID == "" {
			request.Title = title
		}
		prepared, err := p.client.PrepareSend(request)
		if err != nil {
			return err
		}
		receipt, err := p.client.SendPrepared(ctx, prepared)
		if err != nil {
			// BOARD commits the key and exact payload atomically. A later
			// checkpoint replays these same bytes, including after response loss.
			return err
		}
		if threadID == "" {
			threadID = receipt.ThreadID
		}
		if receipt.ThreadID != threadID || receipt.MessageID == "" || receipt.Status != "stored" {
			return boardcommunication.ErrProtocol
		}
		if _, duplicate := stored[receipt.MessageID]; duplicate {
			return boardcommunication.ErrProtocol
		}
		stored[receipt.MessageID] = body
		orderedIDs = append(orderedIDs, receipt.MessageID)
	}
	// Verify the owner-stored page rather than treating a POST response as
	// publication. Pagination stays bounded by the immutable source size.
	cursor := ""
	seenCursors := map[string]bool{}
	verified := 0
	var lastSequence int64
	for pages := 0; pages <= len(chunks); pages++ {
		page, err := p.client.ReadThread(ctx, threadID, boardcommunication.PageRequest{Limit: 10, Cursor: cursor})
		if err != nil {
			return err
		}
		expectedTitle := title
		if bookTarget != nil {
			expectedTitle = bookTarget.Title
		}
		if page.Thread.ID != threadID || page.Thread.Space != route.ChannelID || page.Thread.Title != expectedTitle {
			return boardcommunication.ErrProtocol
		}
		for _, message := range page.Thread.Messages {
			body, expected := stored[message.ID]
			if !expected {
				continue
			}
			if verified >= len(orderedIDs) || message.ID != orderedIDs[verified] || message.Seq <= lastSequence {
				return boardcommunication.ErrProtocol
			}
			if message.Body != body || message.By != route.SenderPrincipalID || message.ChannelID != route.ChannelID || message.ThreadID != threadID ||
				message.Kind != "" || message.ReplyTo != "" || len(message.Mentions) != 0 || !sameTaskMeetingBoardRecipients(message.Recipients, route.Recipients) {
				return boardcommunication.ErrProtocol
			}
			delete(stored, message.ID)
			verified++
			lastSequence = message.Seq
		}
		if len(stored) == 0 {
			return nil
		}
		if page.NextCursor == "" {
			return boardcommunication.ErrProtocol
		}
		if page.NextCursor == cursor || seenCursors[page.NextCursor] {
			return boardcommunication.ErrProtocol
		}
		seenCursors[page.NextCursor] = true
		cursor = page.NextCursor
	}
	return boardcommunication.ErrProtocol
}

func renderTaskMeetingBookBoardMinutes(transcript workstreampersistence.TaskMeetingMinutesTranscript, bookTitle, facilitatorID string) (string, []string, error) {
	if !domainmeeting.ValidTopic(bookTitle) || !domainscheduler.ValidManualTaskMeetingBookClubActorID(facilitatorID) ||
		transcript.CoordinatorActorID != facilitatorID || !sameRuntimeStringSlice(transcript.Audience, domaintask.TaskMeetingBookClubAudienceFor(facilitatorID)) ||
		(transcript.Topic != "" && transcript.Topic != bookTitle) {
		return "", nil, boardcommunication.ErrInvalidRequest
	}
	sections := make(map[string]string, len(transcript.Reports)+len(transcript.Answers))
	for _, report := range transcript.Reports {
		if report.MessageID == "" || report.ActorID == "" || report.Body == "" {
			return "", nil, boardcommunication.ErrInvalidRequest
		}
		var section strings.Builder
		fmt.Fprintf(&section, "\n【%sの発言】\n%s\n", report.ActorID, report.Body)
		for _, concern := range report.Concerns {
			fmt.Fprintf(&section, "\n【%sから%sへの進行依頼】\n%s\n", report.ActorID, facilitatorID, concern.Description)
		}
		sections[string(report.MessageID)] = section.String()
	}
	facilitatorClosures := 0
	for _, answer := range transcript.Answers {
		if answer.MessageID == "" || answer.ActorID == "" || answer.Body == "" {
			return "", nil, boardcommunication.ErrInvalidRequest
		}
		label := fmt.Sprintf("【%s → %s への応答】", answer.ActorID, answer.ReporterID)
		if answer.ActorID == facilitatorID {
			label = fmt.Sprintf("【%s（司会）の閉会】", facilitatorID)
			facilitatorClosures++
		}
		sections[string(answer.MessageID)] = fmt.Sprintf("\n%s\n%s\n", label, answer.Body)
	}
	if facilitatorClosures > 1 {
		return "", nil, boardcommunication.ErrInvalidRequest
	}
	var body strings.Builder
	fmt.Fprintf(&body, "%s\n読書会の結果: %s\n参加者: %s\n", bookTitle, meetingBoardOutcome(transcript.Outcome), strings.Join(transcript.Audience, "、"))
	seen := make(map[string]bool, len(sections))
	for _, id := range transcript.MessageOrder {
		section, found := sections[string(id)]
		if !found || seen[string(id)] {
			return "", nil, boardcommunication.ErrInvalidRequest
		}
		body.WriteString(section)
		seen[string(id)] = true
	}
	if len(seen) != len(sections) {
		return "", nil, boardcommunication.ErrInvalidRequest
	}
	if facilitatorClosures == 0 {
		fmt.Fprintf(&body, "\n【%s（司会）の閉会】\n閉会の発言は記録されていません。\n", facilitatorID)
	}
	body.WriteString("\n以上、読書会の記録。\n")
	if !utf8.ValidString(body.String()) {
		return "", nil, boardcommunication.ErrInvalidRequest
	}
	roster := strings.Join(transcript.Audience, "、")
	if utf8.RuneCountInString(roster) > 200 {
		roster = fmt.Sprintf("%d人", len(transcript.Audience))
	}
	summary := fmt.Sprintf("%s\n読書会の結果: %s\n参加者: %s\n発言: %d件、回答: %d件、司会の閉会: %d件\nすべての発言を、このページ内に順番に掲載します。",
		bookTitle, meetingBoardOutcome(transcript.Outcome), roster, len(transcript.Reports), len(transcript.Answers), facilitatorClosures)
	return bookTitle, splitTaskMeetingBoardMinutes(summary, body.String()), nil
}

func splitTaskMeetingBoardMinutes(summary, body string) []string {
	const contentRunesPerPart = 7900
	runes := []rune(body)
	partCount := (len(runes) + contentRunesPerPart - 1) / contentRunesPerPart
	chunks := make([]string, 1, partCount+1)
	chunks[0] = summary
	for len(runes) > 0 {
		length := min(contentRunesPerPart, len(runes))
		chunks = append(chunks, fmt.Sprintf("読書会の記録（%d/%d）\n%s", len(chunks), partCount, string(runes[:length])))
		runes = runes[length:]
	}
	return chunks
}

func validRuntimeTaskMeetingBookBoardTarget(target runtimeTaskMeetingBookBoardTarget) bool {
	return validRuntimeLivingMeetingBoardID(target.ThreadID) && validRuntimeLivingMeetingBoardID(target.ChannelID) &&
		domainmeeting.ValidTopic(target.Title) && domainscheduler.ValidManualTaskMeetingBookClubActorID(target.FacilitatorID)
}

func sameTaskMeetingBoardRecipients(left, right []string) bool {
	a, b := append([]string{}, left...), append([]string{}, right...)
	sort.Strings(a)
	sort.Strings(b)
	return sameRuntimeStringSlice(a, b)
}

func taskMeetingBoardMessageKey(owner string, key domainmeeting.OccurrenceKey, index int) string {
	// Route/content changes deliberately do not produce another root key:
	// BOARD must reject a conflicting payload for the same occurrence.
	digest := sha256.Sum256([]byte(fmt.Sprintf("taskmeeting.board.v1\x00%s\x00%s\x00%d", owner, key.String(), index)))
	return "taskmeeting-minutes-" + hex.EncodeToString(digest[:])
}

func renderTaskMeetingBoardMinutes(transcript workstreampersistence.TaskMeetingMinutesTranscript) (string, []string, error) {
	if (transcript.Topic == "") != (transcript.Proposer == "") || (transcript.Topic == "") != (transcript.OccurrenceKey.RequestID == "") || transcript.Topic != "" && (!domainmeeting.ValidTopic(transcript.Topic) || transcript.Proposer != domainmeeting.TopicProposer) {
		return "", nil, boardcommunication.ErrInvalidRequest
	}
	title := fmt.Sprintf("報告会 %s %s", transcript.OccurrenceKey.LocalDate, transcript.OccurrenceKey.Slot)
	var body strings.Builder
	fmt.Fprintf(&body, "%s（%s）\n報告会の結果: %s\n参加予定: %s\n", title, transcript.OccurrenceKey.Timezone, meetingBoardOutcome(transcript.Outcome), strings.Join(transcript.Audience, "、"))
	if transcript.Topic != "" {
		fmt.Fprintf(&body, "%sからのお題: %s\n", transcript.Proposer, transcript.Topic)
	}
	if transcript.ReasonCode != "" {
		fmt.Fprintf(&body, "理由: %s\n", transcript.ReasonCode)
	}
	if len(transcript.Unresolved) > 0 {
		fmt.Fprintf(&body, "未解決: %s\n", strings.Join(transcript.Unresolved, "、"))
	}
	utterances := make(map[string]string, len(transcript.Reports)+len(transcript.Answers))
	delivery := make(map[string]string, len(transcript.Messages))
	for _, proof := range transcript.Messages {
		delivery[string(proof.MessageID)] = proof.DeliveryState
	}
	reported := make(map[string]bool, len(transcript.Reports))
	for _, report := range transcript.Reports {
		reported[report.ActorID] = true
		var section strings.Builder
		fmt.Fprintf(&section, "\n【%s：現状・次にやること・悩み】\n共有状態: %s\n%s\n", report.ActorID, meetingBoardDelivery(delivery[string(report.MessageID)]), report.Body)
		fmt.Fprintf(&section, "現状: %s\n次にやること: %s\n", meetingBoardReportField(report.Current), meetingBoardReportField(report.Next))
		if report.ConcernDeclaration == domainmeeting.ConcernsNone {
			section.WriteString("悩み: なし\n")
		} else if report.ConcernDeclaration == domainmeeting.ConcernsNotDisclosed {
			section.WriteString("悩み: 未共有\n")
		}
		for _, concern := range report.Concerns {
			fmt.Fprintf(&section, "悩み: %s\n", concern.Description)
		}
		utterances[string(report.MessageID)] = section.String()
	}
	for _, answer := range transcript.Answers {
		utterances[string(answer.MessageID)] = fmt.Sprintf("\n【%s → %s の悩みへの回答】\n共有状態: %s\n%s\n", answer.ActorID, answer.ReporterID, meetingBoardDelivery(delivery[string(answer.MessageID)]), answer.Body)
	}
	for _, id := range transcript.MessageOrder {
		section, found := utterances[string(id)]
		if !found {
			return "", nil, boardcommunication.ErrInvalidRequest
		}
		body.WriteString(section)
		delete(utterances, string(id))
	}
	if len(utterances) != 0 || !utf8.ValidString(body.String()) {
		return "", nil, boardcommunication.ErrInvalidRequest
	}
	for _, actorID := range transcript.Audience {
		if !reported[actorID] {
			fmt.Fprintf(&body, "\n【%s】\n報告は記録されていません。\n", actorID)
		}
	}
	body.WriteString("\n以上、報告会の記録。\n")
	runes := []rune(body.String())
	const contentRunesPerPart = 7900
	partCount := (len(runes) + contentRunesPerPart - 1) / contentRunesPerPart
	// BOARD also uses the root body as the topic summary. Keep that summary
	// brief, and put every full utterance in the following ordered messages.
	roster := strings.Join(transcript.Audience, "、")
	if utf8.RuneCountInString(roster) > 200 {
		roster = fmt.Sprintf("%d人（全員の一覧は記録本文に掲載）", len(transcript.Audience))
	}
	missing := 0
	for _, actorID := range transcript.Audience {
		if !reported[actorID] {
			missing++
		}
	}
	summary := fmt.Sprintf("%s（%s）\n報告会の結果: %s\n参加予定: %s\n報告: %d/%d人、悩みへの回答: %d件、未報告: %d人\n発言・回答の全文を、このページ内に順番に掲載します。", title, transcript.OccurrenceKey.Timezone, meetingBoardOutcome(transcript.Outcome), roster, len(reported), len(transcript.Audience), len(transcript.Answers), missing)
	if transcript.Topic != "" {
		summary = fmt.Sprintf("%s\n%sからのお題: %s", summary, transcript.Proposer, transcript.Topic)
	}
	chunks := make([]string, 1, partCount+1)
	chunks[0] = summary
	for len(runes) > 0 {
		length := min(contentRunesPerPart, len(runes))
		// Every part has an ordinary heading, so even a source segment made
		// entirely of whitespace is a valid BOARD body. The source is never
		// trimmed; ordered part contents reconstruct the complete transcript.
		chunks = append(chunks, fmt.Sprintf("報告会の記録（%d/%d）\n%s", len(chunks), partCount, string(runes[:length])))
		runes = runes[length:]
	}
	return title, chunks, nil
}

func meetingBoardOutcome(outcome string) string {
	switch outcome {
	case domainmeeting.StatusCompleted:
		return "完了"
	case domainmeeting.StatusPartial:
		return "一部未完了"
	case domainmeeting.StatusMissed:
		return "未開催"
	default:
		return outcome
	}
}

func meetingBoardDelivery(state string) string {
	switch state {
	case domainmeeting.DeliveryDelivered:
		return "全員に共有済み"
	case domainmeeting.DeliveryUnsent:
		return "未送信（生成された発言）"
	case domainmeeting.DeliverySending:
		return "送信中（全員への共有は未確認）"
	case domainmeeting.DeliveryUndelivered:
		return "共有未完了"
	default:
		return "共有結果不明"
	}
}

func meetingBoardReportField(field domainmeeting.ReportField) string {
	if field.Text != "" {
		return field.Text
	}
	return field.State
}
