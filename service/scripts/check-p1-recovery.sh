#!/usr/bin/env bash
# All database fixtures enforce loopback and create disposable per-test schemas.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${JDLG_TEST_MYSQL_DSN:?set the disposable loopback test connection}"
: "${AGENT_MYSQL_TEST_DSN:?set a loopback jdlg_agent_test connection}"
: "${AI_VIDEO_STUDIO_TEST_DSN:?set a loopback jdlg_studio_test connection}"
export TEMPLATE_BUDGET_MYSQL_TEST_DSN="${TEMPLATE_BUDGET_MYSQL_TEST_DSN:-$JDLG_TEST_MYSQL_DSN}"
log="$(mktemp)"
trap 'rm -f "$log"' EXIT
go test -race -count=1 -timeout=6m -v ./agent ./model ./tracking ./notification ./contentimport ./route ./cmd/outcome_inspect ./component ./aivideostudio \
  -run '^Test(ExternalOutcome|OutcomeInspection|AgentDrawMySQL|StudioWorker|PageBookMySQL|AgentPageBookMySQL|ImportRecovery|ImportedDraftLostCommit|NotificationRecovery|LegacyDispatchLateReceiptMySQL|MalformedDispatchCannotSupplyEvidenceMySQL|CancellationFencesBothSidesOfDispatchMySQL|Erasure.*MySQL|CRMDelivery|Pricing.*MySQL|ConfirmedProject|ProjectFeedbackProtects|ProjectNoteOnlyCurrent|P1History|TemplateOrigin|SquareExact|SquareCreatorReads|DesignerRepresentativeUses|DesignerPageMySQLBulkImport|PlanSnapshot|ImageDispatchSettlementMySQL|AgentDrawKnownFailureAndUnknownOutcomeNeverFallback|ImageAttemptsDoNotReplayUnknownOutcome|ImageFallbackDoesNotReplayUncertainOrCompletedSlot|LaoZhangWebUsesPreviousVIPAsFirstFallback|AgentDrawNativePartialRetainsOriginalSlots|SyncImageOutputEvidence|AsyncImageCreationAndSlotIdentity|AsyncImagePollKeepsAcceptedJob|AgentPollDoesNotCarryStaleImagesBetweenReplies|ProviderReceiptIDByteLimit)' | tee "$log"
if grep -q -- '--- SKIP:' "$log"; then
  echo "A required P1 recovery test was skipped." >&2
  exit 1
fi
for name in \
  ConfirmedProjectOnlyConfirmerMayReopen ProjectNoteOnlyCurrentUnchangedVersionDrivesBusinessStatus \
  PricingAuditFailureMySQL PricingConcurrentOperatorsMySQL PricingFrozenTaskMySQL PricingCacheCoherenceMySQL \
  PricingManagementAccessMySQL PricingCreateAndConfigMySQL PricingConfigTextMySQL \
  CRMDeliveryReplaysIndividualChangesAndFiltersPhone CRMDeliverySupersededReceiptCannotRewindOrDelayNewerRevision \
  ExternalOutcomeRecoveryMySQL OutcomeInspectionCommandMySQL AgentDrawMySQLRestartAfterSecondReceiptWriteFault \
  StudioWorkerAcceptedReceiptSurvivesCancellationAndWriteFault ImportRecoveryLostWriteReplyMySQL \
  ImportedDraftLostCommitReplyReadsBackAuthorizedResultMySQL NotificationRecoveryOnlyReclaimsProvenUnsentLeaseMySQL \
  CancellationFencesBothSidesOfDispatchMySQL ErasureKeepsOnlyAnonymousProviderEvidenceMySQL ErasureLocksUnsentAttemptBeforeFinalDeleteMySQL \
  AgentPageBookMySQLPendingHandoff AgentPageBookMySQLWorkspaceLeaseAndRollback PageBookMySQLCrossNodeRecovery PageBookMySQLAdoptsLegacyDraftBeforeFailover \
  LegacyDispatchLateReceiptMySQL MalformedDispatchCannotSupplyEvidenceMySQL SquareExactSnapshotMySQL \
  SquareExactScanBudgetMySQL SquareExactBoundedQueueMySQL SquareExactNextPageBudgetMySQL \
  ConfirmedProjectExplicitReplacementRequiresLatestOwnerDecision SquareExactConcurrentReadersMySQL \
  TemplateOriginAccessMySQL TemplateOriginMismatchMySQL TemplateOriginOverrideMySQL TemplateOriginOwnershipMySQL \
  SquareExactScaleMySQL SquareExactPastFiveHundredMySQL SquareCreatorReadsMySQL DesignerRepresentativeUsesStableLatestTie \
  PlanSnapshotAllocationAndSourceBinding P1HistoryReaderAppendPreservesAll80ReferencesCoverAndCollaborators \
  DesignerPageMySQLBulkImport ImageDispatchSettlementMySQL AgentDrawKnownFailureAndUnknownOutcomeNeverFallback ImageAttemptsDoNotReplayUnknownOutcome ImageFallbackDoesNotReplayUncertainOrCompletedSlot LaoZhangWebUsesPreviousVIPAsFirstFallback \
  AgentDrawNativePartialRetainsOriginalSlots SyncImageOutputEvidence AsyncImageCreationAndSlotIdentity PlanSnapshotKeepsUnregisteredReviewInternal AsyncImagePollKeepsAcceptedJob AgentPollDoesNotCarryStaleImagesBetweenReplies StudioWorkerOversizedReceiptHeldWithFullEvidence StudioWorkerOversizedReceiptCommitReplay StudioWorkerManualReceiptByteLimit ProviderReceiptIDByteLimit; do
  grep -Fq -- "--- PASS: Test${name} (" "$log" || { echo "Missing result for Test${name}" >&2; exit 1; }
done
