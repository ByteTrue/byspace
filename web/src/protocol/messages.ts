import { z } from "zod";
import type { AgentSnapshotPayload as NormalizedAgentSnapshotPayload } from "./domains/agent-payloads.js";
import type { MutableDaemonConfig as NormalizedMutableDaemonConfig } from "./domains/daemon-config.js";
import type {
  PullRequestTimelineItem as NormalizedPullRequestTimelineItem,
  PullRequestTimelineResponse as NormalizedPullRequestTimelineResponse,
} from "./domains/checkout-messages.js";
import type { TerminalActivity as NormalizedTerminalActivity } from "./terminal-activity.js";
import {
  normalizeAgentSlashCommand,
  normalizeAgentSnapshotPayload,
  normalizeAgentSnapshotPayloadOrNull,
  normalizeBySpaceConfigRaw,
  normalizeCheckoutForgeGetCheckDetailsResponsePayload,
  normalizeCheckoutPrStatusPayload,
  normalizeCheckoutStatusUpdate,
  normalizeDirectorySuggestionsResponsePayload,
  normalizeFetchWorkspacesResponsePayload,
  normalizeMutableDaemonConfig,
  normalizeProjectDirectoryErrorCode,
  normalizeProjectRemoveResponsePayload,
  normalizePullRequestTimelineResponse,
  normalizeTerminalInfoFields,
  normalizeWorkspaceDescriptorPayload,
  type AgentSlashCommand as NormalizedAgentSlashCommand,
  type CheckoutCheckDetails as NormalizedCheckoutCheckDetails,
  type CheckoutForgeGetCheckDetailsResponsePayload as NormalizedCheckoutForgeGetCheckDetailsResponsePayload,
  type CheckoutPipeline as NormalizedCheckoutPipeline,
  type CheckoutPipelineStage as NormalizedCheckoutPipelineStage,
  type CheckoutPrStatus as NormalizedCheckoutPrStatus,
  type CheckoutPrStatusPayload as NormalizedCheckoutPrStatusPayload,
  type CheckoutStatusUpdate as NormalizedCheckoutStatusUpdate,
  type DirectorySuggestionsResponsePayload as NormalizedDirectorySuggestionsResponsePayload,
  type FetchWorkspacesResponseMessagePayload as NormalizedFetchWorkspacesResponsePayload,
  type ProjectDirectoryErrorCode as NormalizedProjectDirectoryErrorCode,
  type ProjectRemoveResponsePayload as NormalizedProjectRemoveResponsePayload,
  type WorkspaceDescriptorPayload as NormalizedWorkspaceDescriptorPayload,
} from "./normalize.js";
import {
  AgentAttachmentsSchema,
  TextAttachmentSchema,
  UploadedFileAttachmentSchema,
} from "./agent-attachments.js";
import {
  AgentModeSchema,
  AgentPermissionResponseSchema,
  AgentPermissionUpdateSchema,
} from "./agent-schemas.js";
import {
  BySpaceConfigRawSchema,
  BySpaceLifecycleCommandRawSchema,
  BySpaceMetadataGenerationEntrySchema,
  BySpaceMetadataGenerationSchema,
  BySpaceScriptEntryRawSchema,
  BySpaceWorktreeConfigRawSchema,
} from "./byspace-config-schema.js";
import type {
  BySpaceConfigRaw,
  BySpaceConfigRevision,
  BySpaceMetadataGeneration,
  BySpaceMetadataGenerationEntry,
  BySpaceScriptEntryRaw,
  ProjectConfigRpcError,
} from "./byspace-config-schema.js";
import { DaemonPermissionSchema } from "./daemon-permissions.js";
import {
  McpHubConfigGetRequestSchema,
  McpHubConfigGetResponseSchema,
  McpHubConfigSetRequestSchema,
  McpHubConfigSetResponseSchema,
} from "./mcp-hub/rpc-schemas.js";
import {
  ScheduleCreateRequestSchema,
  ScheduleCreateResponseSchema,
  ScheduleDeleteRequestSchema,
  ScheduleDeleteResponseSchema,
  ScheduleInspectRequestSchema,
  ScheduleInspectResponseSchema,
  ScheduleListRequestSchema,
  ScheduleListResponseSchema,
  ScheduleLogsRequestSchema,
  ScheduleLogsResponseSchema,
  SchedulePauseRequestSchema,
  SchedulePauseResponseSchema,
  ScheduleResumeRequestSchema,
  ScheduleResumeResponseSchema,
  ScheduleRunOnceRequestSchema,
  ScheduleRunOnceResponseSchema,
  ScheduleUpdateRequestSchema,
  ScheduleUpdateResponseSchema,
} from "./schedule/rpc-schemas.js";
import {
  TunnelExposureChangedSchema,
  TunnelExposureCloseRequestSchema,
  TunnelExposureCloseResponseSchema,
  TunnelExposureOpenRequestSchema,
  TunnelExposureOpenResponseSchema,
  TunnelExposuresListRequestSchema,
  TunnelExposuresListResponseSchema,
  TunnelProvidersListRequestSchema,
  TunnelProvidersListResponseSchema,
} from "./tunnels.js";
import {
  AccessAccountAvatarGetRequestSchema,
  AccessAccountAvatarGetResponseSchema,
  AccessAccountAvatarSetRequestSchema,
  AccessAccountAvatarSetResponseSchema,
  AccessAccountRevokeRequestSchema,
  AccessAccountRevokeResponseSchema,
  AccessAccountUpdateRequestSchema,
  AccessAccountUpdateResponseSchema,
  AccessAccountUpsertExternalRequestSchema,
  AccessAccountUpsertExternalResponseSchema,
  AccessAccountsChangedSchema,
  AccessAccountsListRequestSchema,
  AccessAccountsListResponseSchema,
  AccessCredentialRevokeRequestSchema,
  AccessCredentialRevokeResponseSchema,
  AccessInvitationCreateRequestSchema,
  AccessInvitationCreateResponseSchema,
  AccessInvitationListRequestSchema,
  AccessInvitationListResponseSchema,
  AccessInvitationRevokeRequestSchema,
  AccessInvitationRevokeResponseSchema,
  AccessPolicySetRequestSchema,
  AccessPolicySetResponseSchema,
  AccessSessionEvictRequestSchema,
  AccessSessionEvictResponseSchema,
  AccessSessionSetScopeRequestSchema,
  AccessSessionSetScopeResponseSchema,
  AccessStatusGetRequestSchema,
  AccessStatusGetResponseSchema,
} from "./domains/access.js";
import {
  AcpOnboardingPromptRequestMessageSchema,
  AcpOnboardingPromptResponseMessageSchema,
  AgentArchivedMessageSchema,
  AgentArchiveResponseSchema,
  AgentAttentionRequiredMessageSchema,
  AgentConfigApplyRequestMessageSchema,
  AgentConfigApplyResponseMessageSchema,
  AgentCreateResponseSchema,
  AgentDeletedMessageSchema,
  AgentDeleteResponseSchema,
  AgentDetachRequestMessageSchema,
  AgentDetachResponseMessageSchema,
  AgentForkContextRequestMessageSchema,
  AgentForkContextResponseMessageSchema,
  AgentHandoffResolveRequestMessageSchema,
  AgentRewindResolveRequestMessageSchema,
  AgentHandoffResolveResponseMessageSchema,
  AgentRewindResolveResponseMessageSchema,
  AgentImportResponseSchema,
  AgentPermissionRequestMessageSchema,
  AgentPermissionResolvedMessageSchema,
  AgentPermissionRespondResultSchema,
  AgentPermissionResponseMessageSchema,
  AgentRefreshResponseSchema,
  AgentResumeResponseSchema,
  AgentRewindRequestMessageSchema,
  AgentRewindResponseMessageSchema,
  AgentSkillsGetStatusRequestSchema,
  AgentSkillsGetStatusResponseSchema,
  AgentSkillsReconcileRequestSchema,
  AgentSkillsReconcileResponseSchema,
  AgentSkillsSaveSelectionRequestSchema,
  AgentSkillsSaveSelectionResponseSchema,
  AgentSkillsUninstallRequestSchema,
  AgentSkillsUninstallResponseSchema,
  AgentStreamMessageSchema,
  AgentTimelineListPromptsRequestMessageSchema,
  AgentTimelineSearchTextListRequestMessageSchema,
  AgentTimelineListPromptsResponseMessageSchema,
  AgentTimelineSearchTextListResponseMessageSchema,
  AgentTimelineReplacementMessageSchema,
  AgentUpdateMessageSchema,
  ArchiveAgentRequestMessageSchema,
  CancelAgentRequestMessageSchema,
  CancelAgentResponseMessageSchema,
  ClearAgentAttentionMessageSchema,
  ClearAgentAttentionResponseMessageSchema,
  CloseItemsRequestMessageSchema,
  CloseItemsResponseSchema,
  CreateAgentRequestMessageSchema,
  DaemonUpdateCheckAndInstallRequestMessageSchema,
  DaemonUpdateCheckRequestMessageSchema,
  DaemonUpdateGetStateRequestMessageSchema,
  DaemonUpdateInstallRequestMessageSchema,
  DeleteAgentRequestMessageSchema,
  FetchAgentHistoryRequestMessageSchema,
  FetchAgentHistoryResponseMessageSchema,
  FetchAgentRequestMessageSchema,
  FetchAgentResponseMessageSchema,
  FetchAgentTimelineRequestMessageSchema,
  FetchAgentTimelineResponseMessageSchema,
  FetchAgentsRequestMessageSchema,
  FetchAgentsResponseMessageSchema,
  FetchRecentProviderSessionsRequestMessageSchema,
  FetchRecentProviderSessionsResponseMessageSchema,
  SetChangeWatchRequestSchema,
  UpdateAgentSubscriptionRequestSchema,
  ReadAgentSubscriptionRequestSchema,
  AdmitAgentQueueRequestSchema,
  ListAgentQueueRequestSchema,
  WithdrawAgentQueueRequestSchema,
  PromoteAgentQueueRequestSchema,
  ReopenAgentQueueRequestSchema,
  SwitchAgentProviderRequestSchema,
  GetMessageDeliveryRequestSchema,
  SetChangeWatchResponseSchema,
  UpdateAgentSubscriptionResponseSchema,
  ReadAgentSubscriptionResponseSchema,
  AdmitAgentQueueResponseSchema,
  ListAgentQueueResponseSchema,
  WithdrawAgentQueueResponseSchema,
  PromoteAgentQueueResponseSchema,
  ReopenAgentQueueResponseSchema,
  SwitchAgentProviderResponseSchema,
  GetMessageDeliveryResponseSchema,
  GetProvidersSnapshotRequestMessageSchema,
  ImportAgentRequestMessageSchema,
  ListAvailableProvidersRequestMessageSchema,
  ListProviderModelsRequestMessageSchema,
  ListProviderModesRequestMessageSchema,
  PiManageBackgroundTerminalRequestMessageSchema,
  PiManageBackgroundTerminalResponseMessageSchema,
  ProviderDiagnosticRequestMessageSchema,
  ProviderSubagentListRequestMessageSchema,
  ProviderSubagentListResponseMessageSchema,
  ProviderSubagentTimelineRequestMessageSchema,
  ProviderSubagentTimelineResponseMessageSchema,
  ProviderSubagentUpdateMessageSchema,
  ProviderUsageListRequestMessageSchema,
  RefreshAgentRequestMessageSchema,
  RefreshProvidersSnapshotRequestMessageSchema,
  RestartServerRequestMessageSchema,
  ResumeAgentRequestMessageSchema,
  SendAgentMessageRequestSchema,
  SendAgentMessageResponseMessageSchema,
  SetAgentFeatureRequestMessageSchema,
  SetAgentFeatureResponseMessageSchema,
  SetAgentModeRequestMessageSchema,
  SetAgentModeResponseMessageSchema,
  SetAgentModelRequestMessageSchema,
  SetAgentModelResponseMessageSchema,
  SetAgentThinkingRequestMessageSchema,
  SetAgentThinkingResponseMessageSchema,
  SetAgentTimelineSubscriptionRequestMessageSchema,
  SetAgentTimelineSubscriptionResponseMessageSchema,
  ShutdownServerRequestMessageSchema,
  AgentMetadataUpdateRequestSchema,
  UpdateAgentRequestMessageSchema,
  AgentMetadataUpdateResponseSchema,
  UpdateAgentResponseMessageSchema,
  WaitForFinishRequestSchema,
  WaitForFinishResponseMessageSchema,
} from "./domains/agent-messages.js";
import {
  ProviderInstallationCancelUpdateRequestSchema,
  ProviderInstallationCancelUpdateResponseSchema,
  ProviderInstallationCheckRequestSchema,
  ProviderInstallationCheckResponseSchema,
  ProviderInstallationGetUpdateRequestSchema,
  ProviderInstallationGetUpdateResponseSchema,
  ProviderInstallationInspectRequestSchema,
  ProviderInstallationInspectResponseSchema,
  ProviderInstallationUpdateRequestSchema,
  ProviderInstallationUpdateResponseSchema,
} from "./domains/agent-payloads.js";
import {
  BranchSuggestionsRequestSchema,
  BranchSuggestionsResponseSchema,
  CheckoutCheckDetailsSchema,
  CheckoutCommitFileDiffRequestSchema,
  CheckoutCommitFileDiffResponseSchema,
  CheckoutCommitRequestSchema,
  CheckoutCommitResponseSchema,
  CheckoutCommitsListRequestSchema,
  CheckoutCommitsListResponseSchema,
  CheckoutDiffUpdateSchema,
  CheckoutDiscardChangesRequestSchema,
  CheckoutDiscardChangesResponseSchema,
  CheckoutForgeGetCheckDetailsRequestSchema,
  CheckoutForgeGetCheckDetailsResponseSchema,
  CheckoutForgeSetAutoMergeRequestSchema,
  CheckoutForgeSetAutoMergeResponseSchema,
  CheckoutGithubCheckDetailsSchema,
  CheckoutMergeFromBaseRequestSchema,
  CheckoutMergeFromBaseResponseSchema,
  CheckoutMergeRequestSchema,
  CheckoutMergeResponseSchema,
  CheckoutPrCreateRequestSchema,
  CheckoutPrCreateResponseSchema,
  CheckoutPrMergeRequestSchema,
  CheckoutPrMergeResponseSchema,
  CheckoutPrStatusRequestSchema,
  CheckoutPrStatusResponseSchema,
  CheckoutPrStatusSchema,
  CheckoutPullRequestSchema,
  CheckoutPullResponseSchema,
  CheckoutPushRequestSchema,
  CheckoutPushResponseSchema,
  CheckoutRefreshRequestSchema,
  CheckoutRefreshResponseSchema,
  CheckoutRenameBranchRequestSchema,
  CheckoutRenameBranchResponseSchema,
  CheckoutStatusRequestSchema,
  CheckoutStatusResponseSchema,
  CheckoutStatusUpdateSchema,
  CheckoutSwitchBranchRequestSchema,
  CheckoutSwitchBranchResponseSchema,
  CheckoutWorktreeSchema,
  CheckoutWorktreesListRequestSchema,
  CheckoutWorktreesListResponseSchema,
  ForgeSearchItemSchema,
  ForgeSearchRequestSchema,
  ForgeSearchResponseSchema,
  PullRequestTimelineItemSchema,
  PullRequestTimelineRequestSchema,
  PullRequestTimelineResponseSchema,
  StashListRequestSchema,
  StashListResponseSchema,
  StashPopRequestSchema,
  StashPopResponseSchema,
  StashSaveRequestSchema,
  StashSaveResponseSchema,
  SubscribeCheckoutDiffRequestSchema,
  SubscribeCheckoutDiffResponseSchema,
  UnsubscribeCheckoutDiffRequestSchema,
  UnsubscribeCheckoutDiffResponseSchema,
  ValidateBranchRequestSchema,
  ValidateBranchResponseSchema,
} from "./domains/checkout-messages.js";
import {
  ChiefGetStatusRequestSchema,
  ChiefGetStatusResponseSchema,
  ChiefInboxAckRequestSchema,
  ChiefInboxAckResponseSchema,
  ChiefInboxListRequestSchema,
  ChiefInboxListResponseSchema,
  ChiefInventoryListRequestSchema,
  ChiefInventoryListResponseSchema,
  ChiefSessionListRequestSchema,
  ChiefSessionListResponseSchema,
  ChiefSessionManageRequestSchema,
  ChiefSessionManageResponseSchema,
  ChiefStatusUpdateMessageSchema,
  ChiefTriggerRequestSchema,
  ChiefTriggerResponseSchema,
} from "./domains/chief-messages.js";
import {
  AgentProfileListRequestMessageSchema,
  AgentProfileListResponseMessageSchema,
} from "./domains/daemon-config.js";
import {
  ConnectionHeartbeatMessageSchema,
  DaemonAuthPasswordSetRequestSchema,
  DaemonAuthPasswordSetResponseSchema,
  DaemonClientsChangedSchema,
  DaemonClientsListRequestSchema,
  DaemonClientsListResponseSchema,
  DaemonConfigReloadRequestSchema,
  DaemonConfigReloadResponseSchema,
  DaemonGetPairingOfferRequestSchema,
  DaemonGetPairingOfferResponseSchema,
  DaemonGetStatusRequestSchema,
  DaemonGetStatusResponseSchema,
  DaemonRestartResponseSchema,
  DaemonShutdownResponseSchema,
  DaemonTailscaleSetRequestSchema,
  DaemonTailscaleSetResponseSchema,
  DaemonUpdateCheckAndInstallResponseSchema,
  DaemonUpdateCheckResponseSchema,
  DaemonUpdateGetStateResponseSchema,
  DaemonUpdateInstallResponseSchema,
  DaemonUpdateProgressMessageSchema,
  DiagnosticsRequestSchema,
  DiagnosticsResponseSchema,
  GetDaemonConfigRequestMessageSchema,
  GetDaemonConfigResponseMessageSchema,
  NetworkTunnelCreateTicketRequestSchema,
  NetworkTunnelCreateTicketResponseSchema,
  PingMessageSchema,
  PongMessageSchema,
  PushRegisterResponseSchema,
  PushUnregisterRequestSchema,
  PushUnregisterResponseSchema,
  ReadProjectConfigRequestMessageSchema,
  ReadProjectConfigResponseMessageSchema,
  RegisterPushTokenMessageSchema,
  RpcErrorMessageSchema,
  SetDaemonConfigRequestMessageSchema,
  SetDaemonConfigResponseMessageSchema,
  StatusMessageSchema,
  WriteProjectConfigRequestMessageSchema,
  WriteProjectConfigResponseMessageSchema,
} from "./domains/daemon-messages.js";
import {
  FileDownloadTokenRequestSchema,
  FileDownloadTokenResponseSchema,
  FileEntryCreateRequestSchema,
  FileEntryCreateResponseSchema,
  FileEntryDeleteRequestSchema,
  FileEntryDeleteResponseSchema,
  FileEntryDuplicateRequestSchema,
  FileEntryDuplicateResponseSchema,
  FileEntryRenameRequestSchema,
  FileEntryRenameResponseSchema,
  FileExplorerRequestSchema,
  FileExplorerResponseSchema,
  FileSubscribeRequestSchema,
  FileSubscribeResponseSchema,
  FileUnsubscribeRequestSchema,
  FileUnsubscribeResponseSchema,
  FileUpdateSchema,
  FileUploadRequestSchema,
  FileUploadResponseSchema,
  FileVersionSchema,
  FileWriteRequestSchema,
  FileWriteResponseSchema,
  FileWriteResultSchema,
  ProjectIconGetRequestSchema,
  ProjectIconGetResponseSchema,
} from "./domains/file-messages.js";
import {
  HostsAddRequestSchema,
  HostsAddResponseSchema,
  HostsChangedSchema,
  HostsLinkAckSchema,
  HostsLinkOpenRequestSchema,
  HostsLinkOpenResponseSchema,
  HostsListRequestSchema,
  HostsListResponseSchema,
  HostsRemoveRequestSchema,
  HostsRemoveResponseSchema,
  HostsRouteCloseRequestSchema,
  HostsRouteClosedSchema,
  HostsRouteFrameRequestSchema,
  HostsRouteFrameSchema,
  HostsRouteOpenRequestSchema,
  HostsRouteOpenResponseSchema,
  HostsUpdateRequestSchema,
  HostsUpdateResponseSchema,
} from "./domains/hosts-messages.js";
import {
  McpServerAccessChangedSchema,
  McpServerAccessListRequestSchema,
  McpServerAccessListResponseSchema,
  McpServerApprovalCodesCreateRequestSchema,
  McpServerApprovalCodesCreateResponseSchema,
  McpServerApprovalsDecideRequestSchema,
  McpServerApprovalsDecideResponseSchema,
  McpServerConfigureRequestSchema,
  McpServerConfigureResponseSchema,
  McpServerCredentialsRevokeRequestSchema,
  McpServerCredentialsRevokeResponseSchema,
  McpServerGetStatusRequestSchema,
  McpServerGetStatusResponseSchema,
  McpServerStatusChangedSchema,
  McpServerTokensCreateRequestSchema,
  McpServerTokensCreateResponseSchema,
} from "./domains/mcp-server.js";
import {
  GetProvidersSnapshotResponseMessageSchema,
  ListAvailableProvidersResponseSchema,
  ListCommandsRequestSchema,
  ListCommandsResponseSchema,
  ListProviderFeaturesRequestMessageSchema,
  ListProviderFeaturesResponseMessageSchema,
  ListProviderModelsResponseMessageSchema,
  ListProviderModesResponseMessageSchema,
  ProviderDiagnosticResponseMessageSchema,
  ProviderUsageListResponseMessageSchema,
  ProvidersSnapshotUpdateMessageSchema,
  RefreshProvidersSnapshotResponseMessageSchema,
} from "./domains/provider-messages.js";
import {
  CaptureTerminalRequestSchema,
  CaptureTerminalResponseSchema,
  CreateTerminalRequestSchema,
  CreateTerminalResponseSchema,
  KillTerminalRequestSchema,
  KillTerminalResponseSchema,
  ListTerminalsRequestSchema,
  ListTerminalsResponseSchema,
  RenameTerminalRequestSchema,
  RenameTerminalResponseSchema,
  SubscribeTerminalRequestSchema,
  SubscribeTerminalResponseSchema,
  SubscribeTerminalsRequestSchema,
  TerminalAttentionRequiredSchema,
  TerminalCellSchema,
  TerminalCursorSchema,
  TerminalCursorStyleSchema,
  TerminalInputResponseSchema,
  TerminalInputSchema,
  TerminalListSubscribeResponseSchema,
  TerminalListUnsubscribeResponseSchema,
  TerminalShellDetectRequestSchema,
  TerminalShellDetectResponseSchema,
  TerminalStateSchema,
  TerminalStreamExitSchema,
  TerminalUnsubscribeResponseSchema,
  TerminalsChangedSchema,
  UnsubscribeTerminalRequestSchema,
  UnsubscribeTerminalsRequestSchema,
  WorkspaceScriptListRequestSchema,
  WorkspaceScriptStartRequestSchema,
  WorkspaceScriptStopRequestSchema,
  WorkspaceScriptTunnelCloseRequestSchema,
  WorkspaceScriptTunnelOpenRequestSchema,
} from "./domains/terminal-messages.js";
import {
  ArchiveWorkspaceRequestSchema,
  WorkspaceBaseGetRequestSchema,
  WorkspaceBaseSetRequestSchema,
  WorkspaceArchivePreviewRequestSchema,
  WorkspaceArchiveCommitRequestSchema,
  ArchiveWorkspaceResponseMessageSchema,
  WorkspaceBaseGetResponseSchema,
  WorkspaceBaseSetResponseSchema,
  WorkspaceArchivePreviewResponseSchema,
  WorkspaceArchiveCommitResponseSchema,
  BySpaceWorktreeArchiveRequestSchema,
  BySpaceWorktreeArchiveResponseSchema,
  BySpaceWorktreeListRequestSchema,
  BySpaceWorktreeListResponseSchema,
  ChangeRequestCheckoutSourceSchema,
  CreateBySpaceWorktreeRequestSchema,
  CreateBySpaceWorktreeResponseSchema,
  DirectorySuggestionsRequestSchema,
  DirectorySuggestionsResponseSchema,
  FetchWorkspacesRequestMessageSchema,
  FetchWorkspacesResponseMessageSchema,
  FirstAgentContextSchema,
  GithubRepositorySchema,
  OpenProjectRequestSchema,
  OpenProjectResponseMessageSchema,
  ProjectAddRequestSchema,
  ProjectAddResponseSchema,
  ProjectCreateDirectoryErrorCodeSchema,
  ProjectCreateDirectoryRequestSchema,
  ProjectCreateDirectoryResponseSchema,
  ProjectDirectoryListRequestSchema,
  ProjectDirectoryListResponseSchema,
  ProjectGithubCloneProtocolSchema,
  ProjectGithubCloneRequestSchema,
  ProjectGithubCloneResponseSchema,
  ProjectIconSetRequestSchema,
  ProjectIconSetResponseSchema,
  ProjectIconSourceSchema,
  ProjectDiscoverRequestSchema,
  ProjectListRequestMessageSchema,
  ProjectDiscoverResponseSchema,
  ProjectListResponseMessageSchema,
  ProjectRemoveRequestSchema,
  ProjectRemovePreviewRequestSchema,
  ProjectRemoveCommitRequestSchema,
  ProjectRemoveResponsePayloadSchema,
  ProjectRemoveResponseSchema,
  ProjectRemovePreviewResponseSchema,
  ProjectRemoveCommitResponseSchema,
  ProjectRenameRequestSchema,
  ProjectRenameResponsePayloadSchema,
  ProjectRenameResponseSchema,
  ProjectUpdateMessageSchema,
  ScriptStatusUpdateMessageSchema,
  WorkspaceArchiveUndoRequestSchema,
  WorkspaceArchiveUndoResponseMessageSchema,
  WorkspaceClearAttentionRequestSchema,
  WorkspaceClearAttentionResponseSchema,
  WorkspaceCreateRequestSchema,
  WorkspaceCreateResponseSchema,
  WorkspaceDescriptorPayloadSchema,
  WorkspaceGithubSearchRepositoriesRequestSchema,
  WorkspaceGithubSearchRepositoriesResponseSchema,
  WorkspaceLabelAssignmentSetRequestSchema,
  WorkspaceLabelAssignmentSetResponseSchema,
  WorkspaceLabelDeleteInspectRequestSchema,
  WorkspaceLabelDeleteInspectResponseSchema,
  WorkspaceLabelDeleteRequestSchema,
  WorkspaceLabelDeleteResponseSchema,
  WorkspaceLabelListRequestSchema,
  WorkspaceLabelListResponseSchema,
  WorkspaceLabelUpdateRequestSchema,
  WorkspaceLabelUpdateResponseSchema,
  WorkspaceLabelUpdateSchema,
  WorkspaceMarkUnreadRequestSchema,
  WorkspaceMarkUnreadResponseSchema,
  WorkspaceMetadataPatchRequestSchema,
  WorkspaceMetadataPatchResponseSchema,
  WorkspacePinSetRequestSchema,
  WorkspacePinSetResponsePayloadSchema,
  WorkspacePinSetResponseSchema,
  WorkspaceProjectDescriptorPayloadSchema,
  WorkspaceArchiveListRequestSchema,
  WorkspaceRecoveryInspectRequestSchema,
  WorkspaceArchiveListResponseSchema,
  WorkspaceRecoveryInspectResponseSchema,
  WorkspaceRecoveryRestoreRequestSchema,
  WorkspaceRecoveryRestoreResponseSchema,
  WorkspaceRecoveryStateSchema,
  WorkspaceScriptHealthSchema,
  WorkspaceScriptLifecycleSchema,
  WorkspaceScriptListResponseMessageSchema,
  WorkspaceScriptPayloadSchema,
  WorkspaceScriptStartResponseMessageSchema,
  WorkspaceScriptStopResponseMessageSchema,
  WorkspaceScriptTunnelCloseResponseSchema,
  WorkspaceScriptTunnelOpenResponseSchema,
  WorkspaceSetupProgressMessageSchema,
  WorkspaceSetupRunRequestSchema,
  WorkspaceSetupRunResponseMessageSchema,
  WorkspaceSetupSnapshotSchema,
  WorkspaceSetupStatusRequestSchema,
  WorkspaceSetupStatusResponseMessageSchema,
  WorkspaceUpdateMessageSchema,
} from "./domains/workspace-messages.js";
export {
  ACCESS_PERMISSION_PRESETS,
  AccessAccountAvatarGetRequestSchema,
  AccessAccountAvatarGetResponseSchema,
  AccessAccountAvatarSetRequestSchema,
  AccessAccountAvatarSetResponseSchema,
  AccessAccountEntrySchema,
  AccessAccountRevokeRequestSchema,
  AccessAccountRevokeResponseSchema,
  AccessAccountSummarySchema,
  AccessAccountUpdateRequestSchema,
  AccessAccountUpdateResponseSchema,
  AccessAccountUpsertExternalRequestSchema,
  AccessAccountUpsertExternalResponseSchema,
  AccessAccountsChangedSchema,
  AccessAccountsListRequestSchema,
  AccessAccountsListResponseSchema,
  AccessAvatarPayloadSchema,
  AccessAvatarSourceSchema,
  AccessCredentialRevokeRequestSchema,
  AccessCredentialRevokeResponseSchema,
  AccessCredentialSummarySchema,
  AccessInvitationCreateRequestSchema,
  AccessInvitationCreateResponseSchema,
  AccessInvitationListRequestSchema,
  AccessInvitationListResponseSchema,
  AccessInvitationRevokeRequestSchema,
  AccessInvitationRevokeResponseSchema,
  AccessInvitationSummarySchema,
  AccessInvitationTargetKindSchema,
  AccessPolicySchema,
  AccessPolicySetRequestSchema,
  AccessPolicySetResponseSchema,
  AccessSessionEvictRequestSchema,
  AccessSessionEvictResponseSchema,
  AccessSessionSetScopeRequestSchema,
  AccessSessionSetScopeResponseSchema,
  AccessStatusGetRequestSchema,
  AccessStatusGetResponseSchema,
  SessionScopeSchema,
} from "./domains/access.js";
export type {
  AccessInvitationCreateRequest,
  AccessInvitationSummary,
  AccessPermissionPreset,
  SessionScope,
} from "./domains/access.js";
export {
  AcpOnboardingPromptRequestMessageSchema,
  AcpOnboardingPromptResponseMessageSchema,
  ActiveTurnBehaviorSchema,
  AgentArchivedMessageSchema,
  AgentArchiveResponseSchema,
  AgentAttentionRequiredMessageSchema,
  AgentConfigApplyRequestMessageSchema,
  AgentConfigApplyResponseMessageSchema,
  AgentConfigApplySchema,
  AgentCreateResponseSchema,
  AgentDeletedMessageSchema,
  AgentDeleteResponseSchema,
  AgentDetachRequestMessageSchema,
  AgentDetachResponseMessageSchema,
  AgentForkContextRequestMessageSchema,
  AgentForkContextResponseMessageSchema,
  AgentHandoffResolveRequestMessageSchema,
  AgentRewindResolveRequestMessageSchema,
  AgentHandoffResolveResponseMessageSchema,
  AgentRewindResolveResponseMessageSchema,
  AgentImportResponseSchema,
  AgentListMessageSchema,
  AgentPermissionRequestMessageSchema,
  AgentPermissionResolvedMessageSchema,
  AgentPermissionRespondResultSchema,
  AgentPermissionResponseMessageSchema,
  AgentRefreshResponseSchema,
  AgentResumeResponseSchema,
  AgentRewindModeSchema,
  AgentRewindRequestMessageSchema,
  AgentRewindResponseMessageSchema,
  AgentSearchMatchFieldSchema,
  AgentSearchMatchSchema,
  AgentSkillOperationSchema,
  AgentSkillsConfirmationSchema,
  AgentSkillsGetStatusRequestSchema,
  AgentSkillsGetStatusResponseSchema,
  AgentSkillsReconcileRequestSchema,
  AgentSkillsReconcileResponseSchema,
  AgentSkillsSaveResultSchema,
  AgentSkillsSaveSelectionRequestSchema,
  AgentSkillsSaveSelectionResponseSchema,
  AgentSkillsStatusSchema,
  AgentSkillsUninstallRequestSchema,
  AgentSkillsUninstallResponseSchema,
  AgentStreamMessageSchema,
  AgentTimelineCursorSchema,
  AgentTimelineEntryPayloadSchema,
  AgentTimelineListPromptsRequestMessageSchema,
  AgentTimelineSearchTextListRequestMessageSchema,
  AgentTimelineListPromptsResponseMessageSchema,
  AgentTimelineSearchTextListResponseMessageSchema,
  AgentTimelineReplacementMessageSchema,
  AgentUpdateMessageSchema,
  ArchiveAgentRequestMessageSchema,
  CancelAgentRequestMessageSchema,
  CancelAgentResponseMessageSchema,
  ClearAgentAttentionMessageSchema,
  ClearAgentAttentionResponseMessageSchema,
  CloseItemsRequestMessageSchema,
  CloseItemsResponseSchema,
  CreateAgentRequestMessageSchema,
  CreateAgentWorktreeTargetSchema,
  DaemonUpdateCheckAndInstallRequestMessageSchema,
  DaemonUpdateCheckRequestMessageSchema,
  DaemonUpdateGetStateRequestMessageSchema,
  DaemonUpdateInstallRequestMessageSchema,
  DeleteAgentRequestMessageSchema,
  FetchAgentHistoryRequestMessageSchema,
  FetchAgentHistoryResponseMessageSchema,
  FetchAgentRequestMessageSchema,
  FetchAgentResponseMessageSchema,
  FetchAgentTimelineRequestMessageSchema,
  FetchAgentTimelineResponseMessageSchema,
  FetchAgentsRequestMessageSchema,
  FetchAgentsResponseMessageSchema,
  FetchRecentProviderSessionsRequestMessageSchema,
  FetchRecentProviderSessionsResponseMessageSchema,
  SetChangeWatchRequestSchema,
  UpdateAgentSubscriptionRequestSchema,
  ReadAgentSubscriptionRequestSchema,
  AdmitAgentQueueRequestSchema,
  ListAgentQueueRequestSchema,
  WithdrawAgentQueueRequestSchema,
  PromoteAgentQueueRequestSchema,
  ReopenAgentQueueRequestSchema,
  SwitchAgentProviderRequestSchema,
  GetMessageDeliveryRequestSchema,
  SetChangeWatchResponseSchema,
  UpdateAgentSubscriptionResponseSchema,
  ReadAgentSubscriptionResponseSchema,
  AdmitAgentQueueResponseSchema,
  ListAgentQueueResponseSchema,
  WithdrawAgentQueueResponseSchema,
  PromoteAgentQueueResponseSchema,
  ReopenAgentQueueResponseSchema,
  SwitchAgentProviderResponseSchema,
  GetMessageDeliveryResponseSchema,
  GetProvidersSnapshotRequestMessageSchema,
  ImportAgentRequestMessageSchema,
  ListAvailableProvidersRequestMessageSchema,
  ListProviderModelsRequestMessageSchema,
  ListProviderModesRequestMessageSchema,
  PiManageBackgroundTerminalRequestMessageSchema,
  PiManageBackgroundTerminalResponseMessageSchema,
  ProviderAccountUsageSchema,
  ProviderDiagnosticRequestMessageSchema,
  ProviderSubagentDescriptorPayloadSchema,
  ProviderSubagentListRequestMessageSchema,
  ProviderSubagentListResponseMessageSchema,
  ProviderSubagentTimelineRequestMessageSchema,
  ProviderSubagentTimelineResponseMessageSchema,
  ProviderSubagentUpdateMessageSchema,
  ProviderSwitchSchema,
  ProviderUsageBalanceSchema,
  ProviderUsageListRequestMessageSchema,
  ProviderUsageWindowSchema,
  RefreshAgentRequestMessageSchema,
  RefreshProvidersSnapshotRequestMessageSchema,
  RestartServerRequestMessageSchema,
  ResumeAgentRequestMessageSchema,
  SendAgentMessageRequestSchema,
  SendAgentMessageResponseMessageSchema,
  SendAgentMessageSchema,
  SetAgentFeatureRequestMessageSchema,
  SetAgentFeatureResponseMessageSchema,
  SetAgentModeRequestMessageSchema,
  SetAgentModeResponseMessageSchema,
  SetAgentModelRequestMessageSchema,
  SetAgentModelResponseMessageSchema,
  SetAgentThinkingRequestMessageSchema,
  SetAgentThinkingResponseMessageSchema,
  SetAgentTimelineSubscriptionRequestMessageSchema,
  SetAgentTimelineSubscriptionResponseMessageSchema,
  ShutdownServerRequestMessageSchema,
  AgentMetadataUpdateRequestSchema,
  UpdateAgentRequestMessageSchema,
  AgentMetadataUpdateResponseSchema,
  UpdateAgentResponseMessageSchema,
  WaitForFinishRequestSchema,
  WaitForFinishResponseMessageSchema,
} from "./domains/agent-messages.js";
export type {
  ActiveTurnBehavior,
  AgentConfigApply,
  AgentSearchMatch,
  AgentSkillOperation,
  AgentSkillsConfirmation,
  AgentSkillsSaveResult,
  AgentSkillsStatus,
  CreateAgentWorktreeTarget,
  ProviderSubagentDescriptorPayload,
  ProviderSwitch,
} from "./domains/agent-messages.js";
export {
  AgentFeatureSchema,
  AgentFeatureSelectSchema,
  AgentFeatureToggleSchema,
  AgentPermissionRequestPayloadSchema,
  AgentSnapshotPayloadSchema,
  AgentStatusSchema,
  AgentStreamEventPayloadSchema,
  AgentTimelineItemPayloadSchema,
  CompactProviderSnapshotEntrySchema,
  CompactProviderSnapshotModelSchema,
  CompactProviderSnapshotSchema,
  ProviderInstallationCancelUpdateRequestSchema,
  ProviderInstallationCancelUpdateResponseSchema,
  ProviderInstallationCheckRequestSchema,
  ProviderInstallationCheckResponseSchema,
  ProviderInstallationCheckSchema,
  ProviderInstallationGetUpdateRequestSchema,
  ProviderInstallationGetUpdateResponseSchema,
  ProviderInstallationInspectRequestSchema,
  ProviderInstallationInspectResponseSchema,
  ProviderInstallationOperationSchema,
  ProviderInstallationSchema,
  ProviderInstallationUpdateRequestSchema,
  ProviderInstallationUpdateResponseSchema,
  ProviderSnapshotEntrySchema,
  ProviderSnapshotThinkingSetSchema,
  RecentProviderSessionDescriptorPayloadSchema,
} from "./domains/agent-payloads.js";
export type {
  AgentSnapshotPayload,
  AgentStreamEventPayload,
  RecentProviderSessionDescriptorPayload,
} from "./domains/agent-payloads.js";
export {
  BranchSuggestionsRequestSchema,
  BranchSuggestionsResponseSchema,
  CheckoutCheckDetailsSchema,
  CheckoutCommitFileDiffRequestSchema,
  CheckoutCommitFileDiffResponseSchema,
  CheckoutCommitRequestSchema,
  CheckoutCommitResponseSchema,
  CheckoutCommitsListRequestSchema,
  CheckoutCommitsListResponseSchema,
  CheckoutDiffUpdateSchema,
  CheckoutDiscardChangesRequestSchema,
  CheckoutDiscardChangesResponseSchema,
  CheckoutForgeGetCheckDetailsRequestSchema,
  CheckoutForgeGetCheckDetailsResponseSchema,
  CheckoutForgeSetAutoMergeRequestSchema,
  CheckoutForgeSetAutoMergeResponseSchema,
  CheckoutGithubCheckDetailsSchema,
  CheckoutMergeFromBaseRequestSchema,
  CheckoutMergeFromBaseResponseSchema,
  CheckoutMergeRequestSchema,
  CheckoutMergeResponseSchema,
  CheckoutPrCreateRequestSchema,
  CheckoutPrCreateResponseSchema,
  CheckoutPrMergeRequestSchema,
  CheckoutPrMergeResponseSchema,
  CheckoutPrStatusRequestSchema,
  CheckoutPrStatusResponseSchema,
  CheckoutPrStatusSchema,
  CheckoutPullRequestSchema,
  CheckoutPullResponseSchema,
  CheckoutPushRequestSchema,
  CheckoutPushResponseSchema,
  CheckoutRefreshRequestSchema,
  CheckoutRefreshResponseSchema,
  CheckoutRenameBranchRequestSchema,
  CheckoutRenameBranchResponseSchema,
  CheckoutStatusRequestSchema,
  CheckoutStatusResponseSchema,
  CheckoutStatusUpdateSchema,
  CheckoutSwitchBranchRequestSchema,
  CheckoutSwitchBranchResponseSchema,
  CheckoutWorktreeSchema,
  CheckoutWorktreesListRequestSchema,
  CheckoutWorktreesListResponseSchema,
  ForgeAuthStateSchema,
  ForgeSearchItemSchema,
  ForgeSearchKindSchema,
  ForgeSearchRequestSchema,
  ForgeSearchResponseSchema,
  PullRequestTimelineItemSchema,
  PullRequestTimelineRequestSchema,
  PullRequestTimelineResponseSchema,
  StashListRequestSchema,
  StashListResponseSchema,
  StashPopRequestSchema,
  StashPopResponseSchema,
  StashSaveRequestSchema,
  StashSaveResponseSchema,
  SubscribeCheckoutDiffRequestSchema,
  SubscribeCheckoutDiffResponseSchema,
  UnsubscribeCheckoutDiffRequestSchema,
  UnsubscribeCheckoutDiffResponseSchema,
  ValidateBranchRequestSchema,
  ValidateBranchResponseSchema,
} from "./domains/checkout-messages.js";
export type { ForgeAuthState } from "./domains/checkout-messages.js";
export {
  ChiefCronJobSnapshotSchema,
  ChiefGetStatusRequestSchema,
  ChiefGetStatusResponseSchema,
  ChiefInboxAckRequestSchema,
  ChiefInboxAckResponseSchema,
  ChiefInboxListRequestSchema,
  ChiefInboxListResponseSchema,
  ChiefInventoryCommandSchema,
  ChiefInventoryListRequestSchema,
  ChiefInventoryListResponseSchema,
  ChiefNativeSessionSchema,
  ChiefRuntimeStatusSchema,
  ChiefSessionListRequestSchema,
  ChiefSessionListResponseSchema,
  ChiefSessionManageActionSchema,
  ChiefSessionManageRequestSchema,
  ChiefSessionManageResponseSchema,
  ChiefStatusUpdateMessageSchema,
  ChiefTelegramRuntimeStatusSchema,
  ChiefTriggerActionSchema,
  ChiefTriggerRequestSchema,
  ChiefTriggerResponseSchema,
} from "./domains/chief-messages.js";
export type {
  ChiefCronJobSnapshot,
  ChiefRuntimeStatus,
  ChiefTelegramRuntimeStatus,
  ChiefTriggerAction,
} from "./domains/chief-messages.js";
export {
  AGENT_PROFILE_TIERS,
  AGENT_PROFILE_TIER_RANKS,
  AGENT_SKILL_TARGET_IDS,
  AgentProfileSchema,
  AgentProfileTierSchema,
  AgentSkillSelectionSchema,
  AgentSkillTargetIdSchema,
  AgentSkillTargetsSchema,
  ChiefConfigPatchSchema,
  ChiefConfigSchema,
  ChiefDreamConfigSchema,
  ChiefDreamPatchConfigSchema,
  ChiefHeartbeatConfigSchema,
  ChiefHeartbeatPatchConfigSchema,
  ChiefProviderOptionsSchema,
  ChiefProviderSchema,
  ChiefTelegramConfigSchema,
  ChiefTelegramPatchConfigSchema,
  DEFAULT_AGENT_PROFILE_TIER,
  DaemonPairingOfferSchema,
  DaemonUpdatePreferencesSchema,
  KeepAwakeLevelSchema,
  MutableDaemonConfigPatchSchema,
  MutableDaemonConfigSchema,
  RELAY_ENDPOINT_STATUSES,
  RelayEndpointSchema,
  RelayEndpointStateSchema,
  RelayEndpointStatusSchema,
  TERMINAL_AGENT_HOOK_PROVIDER_IDS,
  TerminalAgentHookProviderIdSchema,
  TerminalAgentHookSettingsSchema,
  resolveAgentProfileTier,
} from "./domains/daemon-config.js";
export type {
  AgentProfile,
  AgentProfileTier,
  AgentSkillSelection,
  AgentSkillTargetId,
  AgentSkillTargets,
  ChiefConfig,
  ChiefConfigPatch,
  ChiefDreamConfig,
  ChiefHeartbeatConfig,
  ChiefProvider,
  ChiefTelegramConfig,
  DaemonPairingOffer,
  KeepAwakeLevel,
  MutableDaemonConfig,
  MutableDaemonConfigPatch,
  RelayEndpoint,
  RelayEndpointState,
  RelayEndpointStatus,
  TerminalAgentHookProviderId,
  TerminalAgentHookSettings,
} from "./domains/daemon-config.js";
export {
  AgentCreateFailedStatusPayloadSchema,
  AgentCreatedStatusPayloadSchema,
  AgentRefreshedStatusPayloadSchema,
  AgentResumedStatusPayloadSchema,
  ConnectionHeartbeatMessageSchema,
  DaemonAuthPasswordSetRequestSchema,
  DaemonAuthPasswordSetResponseSchema,
  DaemonClientsChangedSchema,
  DaemonClientsListRequestSchema,
  DaemonClientsListResponseSchema,
  DaemonConfigChangedStatusPayloadSchema,
  DaemonConfigReloadRequestSchema,
  DaemonConfigReloadResponseSchema,
  DaemonGetPairingOfferRequestSchema,
  DaemonGetPairingOfferResponseSchema,
  DaemonGetStatusRequestSchema,
  DaemonGetStatusResponseSchema,
  DaemonRestartResponseSchema,
  DaemonSessionSummarySchema,
  DaemonShutdownResponseSchema,
  DaemonTailscaleSetRequestSchema,
  DaemonTailscaleSetResponseSchema,
  DaemonUpdateCheckAndInstallResponseSchema,
  DaemonUpdateCheckResponseSchema,
  DaemonUpdateGetStateResponseSchema,
  DaemonUpdateInstallResponseSchema,
  DaemonUpdatePhaseSchema,
  DaemonUpdateProgressMessageSchema,
  DaemonUpdateProgressPhaseSchema,
  DaemonUpdateRefusalSchema,
  DaemonUpdateStateSchema,
  DiagnosticsRequestSchema,
  DiagnosticsResponseSchema,
  ExtraListenerStatusSchema,
  GetDaemonConfigRequestMessageSchema,
  GetDaemonConfigResponseMessageSchema,
  KnownStatusPayloadSchema,
  NetworkTunnelCreateTicketRequestSchema,
  NetworkTunnelCreateTicketResponseSchema,
  PingMessageSchema,
  PongMessageSchema,
  PushRegisterResponseSchema,
  PushUnregisterRequestSchema,
  PushUnregisterResponseSchema,
  ReadProjectConfigRequestMessageSchema,
  ReadProjectConfigResponseMessageSchema,
  RegisterPushTokenMessageSchema,
  RestartRequestedStatusPayloadSchema,
  RpcErrorMessageSchema,
  SetDaemonConfigRequestMessageSchema,
  SetDaemonConfigResponseMessageSchema,
  ShutdownRequestedStatusPayloadSchema,
  StatusMessageSchema,
  TailscaleStatusSchema,
  WriteProjectConfigRequestMessageSchema,
  WriteProjectConfigResponseMessageSchema,
} from "./domains/daemon-messages.js";
export type {
  DaemonSessionSummary,
  DaemonTailscaleSetResponse,
  DaemonUpdateCheckAndInstallResponse,
  DaemonUpdateInstallResponse,
  DaemonUpdateProgressMessage,
  DaemonUpdateProgressPhase,
  DaemonUpdateRefusal,
  DaemonUpdateState,
  ExtraListenerStatus,
  KnownStatusPayload,
  TailscaleStatus,
} from "./domains/daemon-messages.js";
export {
  FileDownloadTokenRequestSchema,
  FileDownloadTokenResponseSchema,
  FileEntryCreateRequestSchema,
  FileEntryCreateResponseSchema,
  FileEntryDeleteRequestSchema,
  FileEntryDeleteResponseSchema,
  FileEntryDuplicateRequestSchema,
  FileEntryDuplicateResponseSchema,
  FileEntryRenameRequestSchema,
  FileEntryRenameResponseSchema,
  FileExplorerRequestSchema,
  FileExplorerResponseSchema,
  FileSubscribeRequestSchema,
  FileSubscribeResponseSchema,
  FileUnsubscribeRequestSchema,
  FileUnsubscribeResponseSchema,
  FileUpdateSchema,
  FileUploadRequestSchema,
  FileUploadResponseSchema,
  FileVersionSchema,
  FileWriteRequestSchema,
  FileWriteResponseSchema,
  FileWriteResultSchema,
  ProjectIconGetRequestSchema,
  ProjectIconGetResponseSchema,
} from "./domains/file-messages.js";
export {
  HostAddSchema,
  HostDirectorySchema,
  HostMetadataSchema,
  HostSummarySchema,
  HostUpdateSchema,
  HostsAddRequestSchema,
  HostsAddResponseSchema,
  HostsChangedSchema,
  HostsLinkAckSchema,
  HostsLinkOpenRequestSchema,
  HostsLinkOpenResponseSchema,
  HostsListRequestSchema,
  HostsListResponseSchema,
  HostsRemoveRequestSchema,
  HostsRemoveResponseSchema,
  HostsRouteCloseRequestSchema,
  HostsRouteClosedSchema,
  HostsRouteFrameRequestSchema,
  HostsRouteFrameSchema,
  HostsRouteOpenRequestSchema,
  HostsRouteOpenResponseSchema,
  HostsUpdateRequestSchema,
  HostsUpdateResponseSchema,
} from "./domains/hosts-messages.js";
export type { HostAdd, HostDirectory, HostSummary, HostUpdate } from "./domains/hosts-messages.js";
export {
  MCP_SERVER_PERMISSION_PRESETS,
  MCP_SERVER_PERMISSION_PRESET_ORDER,
  McpServerAccessChangedSchema,
  McpServerAccessListRequestSchema,
  McpServerAccessListResponseSchema,
  McpServerApprovalCodesCreateRequestSchema,
  McpServerApprovalCodesCreateResponseSchema,
  McpServerApprovalSchema,
  McpServerApprovalsDecideRequestSchema,
  McpServerApprovalsDecideResponseSchema,
  McpServerAuthKindSchema,
  McpServerAuthSettingsSchema,
  McpServerConfigureAuthPatchSchema,
  McpServerConfigureRequestSchema,
  McpServerConfigureResponseSchema,
  McpServerCredentialSchema,
  McpServerCredentialsRevokeRequestSchema,
  McpServerCredentialsRevokeResponseSchema,
  McpServerGetStatusRequestSchema,
  McpServerGetStatusResponseSchema,
  McpServerStatusChangedSchema,
  McpServerStatusSchema,
  McpServerTokensCreateRequestSchema,
  McpServerTokensCreateResponseSchema,
  McpServerTunnelStatusSchema,
  matchMcpServerPermissionPreset,
} from "./domains/mcp-server.js";
export type {
  McpServerAccess,
  McpServerApproval,
  McpServerAuthKind,
  McpServerAuthSettings,
  McpServerConfigureAuthPatch,
  McpServerCredential,
  McpServerPermissionPreset,
  McpServerStatus,
  McpServerTunnelStatus,
} from "./domains/mcp-server.js";
export {
  GetProvidersSnapshotResponseMessageSchema,
  ListAvailableProvidersResponseSchema,
  ListCommandsRequestSchema,
  ListCommandsResponseSchema,
  ListProviderFeaturesRequestMessageSchema,
  ListProviderFeaturesResponseMessageSchema,
  ListProviderModelsResponseMessageSchema,
  ListProviderModesResponseMessageSchema,
  ProviderDiagnosticResponseMessageSchema,
  ProviderUsageListResponseMessageSchema,
  ProvidersSnapshotUpdateMessageSchema,
  RefreshProvidersSnapshotResponseMessageSchema,
} from "./domains/provider-messages.js";
export {
  CaptureTerminalRequestSchema,
  CaptureTerminalResponseSchema,
  CreateTerminalRequestSchema,
  CreateTerminalResponseSchema,
  DetectedShellSchema,
  KillTerminalRequestSchema,
  KillTerminalResponseSchema,
  ListTerminalsRequestSchema,
  ListTerminalsResponseSchema,
  RenameTerminalRequestSchema,
  RenameTerminalResponseSchema,
  SubscribeTerminalRequestSchema,
  SubscribeTerminalResponseSchema,
  SubscribeTerminalsRequestSchema,
  TerminalAttentionRequiredSchema,
  TerminalCellSchema,
  TerminalCursorSchema,
  TerminalCursorStyleSchema,
  TerminalInputResponseSchema,
  TerminalInputSchema,
  TerminalListSubscribeResponseSchema,
  TerminalListUnsubscribeResponseSchema,
  TerminalShellDetectRequestSchema,
  TerminalShellDetectResponseSchema,
  TerminalStateSchema,
  TerminalStreamExitSchema,
  TerminalUnsubscribeResponseSchema,
  TerminalsChangedSchema,
  UnsubscribeTerminalRequestSchema,
  UnsubscribeTerminalsRequestSchema,
  WorkspaceScriptListRequestSchema,
  WorkspaceScriptStartRequestSchema,
  WorkspaceScriptStopRequestSchema,
  WorkspaceScriptTunnelCloseRequestSchema,
  WorkspaceScriptTunnelOpenRequestSchema,
} from "./domains/terminal-messages.js";
export type { DetectedShell } from "./domains/terminal-messages.js";
export {
  ArchiveWorkspaceRequestSchema,
  WorkspaceBaseGetRequestSchema,
  WorkspaceBaseSetRequestSchema,
  WorkspaceArchivePreviewRequestSchema,
  WorkspaceArchiveCommitRequestSchema,
  ArchiveWorkspaceResponseMessageSchema,
  WorkspaceBaseGetResponseSchema,
  WorkspaceBaseSetResponseSchema,
  WorkspaceArchivePreviewResponseSchema,
  WorkspaceArchiveCommitResponseSchema,
  BySpaceWorktreeArchiveRequestSchema,
  BySpaceWorktreeArchiveResponseSchema,
  BySpaceWorktreeListRequestSchema,
  BySpaceWorktreeListResponseSchema,
  ChangeRequestCheckoutSourceSchema,
  CreateBySpaceWorktreeRequestSchema,
  CreateBySpaceWorktreeResponseSchema,
  DirectorySuggestionsRequestSchema,
  DirectorySuggestionsResponseSchema,
  FetchWorkspacesRequestMessageSchema,
  FetchWorkspacesResponseMessageSchema,
  FirstAgentContextSchema,
  GithubRepositorySchema,
  OpenProjectRequestSchema,
  OpenProjectResponseMessageSchema,
  ProjectAddRequestSchema,
  ProjectAddResponseSchema,
  ProjectCreateDirectoryErrorCodeSchema,
  ProjectCreateDirectoryRequestSchema,
  ProjectCreateDirectoryResponseSchema,
  ProjectDirectoryListRequestSchema,
  ProjectDirectoryListResponseSchema,
  ProjectGithubCloneProtocolSchema,
  ProjectGithubCloneRequestSchema,
  ProjectGithubCloneResponseSchema,
  ProjectIconSetRequestSchema,
  ProjectIconSetResponseSchema,
  ProjectIconSourceSchema,
  ProjectDiscoverRequestSchema,
  ProjectListRequestMessageSchema,
  ProjectDiscoverResponseSchema,
  ProjectListResponseMessageSchema,
  ProjectRemoveRequestSchema,
  ProjectRemovePreviewRequestSchema,
  ProjectRemoveCommitRequestSchema,
  ProjectRemoveResponsePayloadSchema,
  ProjectRemoveResponseSchema,
  ProjectRemovePreviewResponseSchema,
  ProjectRemoveCommitResponseSchema,
  ProjectRenameRequestSchema,
  ProjectRenameResponsePayloadSchema,
  ProjectRenameResponseSchema,
  ProjectUpdateMessageSchema,
  ScriptStatusUpdateMessageSchema,
  WorkspaceArchiveUndoRequestSchema,
  WorkspaceArchiveUndoResponseMessageSchema,
  WorkspaceClearAttentionRequestSchema,
  WorkspaceClearAttentionResponseSchema,
  WorkspaceCreateRequestSchema,
  WorkspaceCreateResponseSchema,
  WorkspaceDescriptorPayloadSchema,
  WorkspaceGitHubRuntimePayloadSchema,
  WorkspaceGithubSearchRepositoriesRequestSchema,
  WorkspaceGithubSearchRepositoriesResponseSchema,
  WorkspaceLabelAssignmentSetRequestSchema,
  WorkspaceLabelAssignmentSetResponseSchema,
  WorkspaceLabelColorSchema,
  WorkspaceLabelDefinitionSchema,
  WorkspaceLabelDeleteInspectRequestSchema,
  WorkspaceLabelDeleteInspectResponseSchema,
  WorkspaceLabelDeleteRequestSchema,
  WorkspaceLabelDeleteResponseSchema,
  WorkspaceLabelListRequestSchema,
  WorkspaceLabelListResponseSchema,
  WorkspaceLabelUpdateRequestSchema,
  WorkspaceLabelUpdateResponseSchema,
  WorkspaceLabelUpdateSchema,
  WorkspaceMarkUnreadRequestSchema,
  WorkspaceMarkUnreadResponseSchema,
  WorkspaceMetadataPatchRequestSchema,
  WorkspaceMetadataPatchResponseSchema,
  WorkspacePinSetRequestSchema,
  WorkspacePinSetResponsePayloadSchema,
  WorkspacePinSetResponseSchema,
  WorkspaceProjectDescriptorPayloadSchema,
  WorkspaceArchiveListRequestSchema,
  WorkspaceRecoveryInspectRequestSchema,
  WorkspaceArchiveListResponseSchema,
  WorkspaceRecoveryInspectResponseSchema,
  WorkspaceRecoveryRestoreRequestSchema,
  WorkspaceRecoveryRestoreResponseSchema,
  WorkspaceRecoveryStateSchema,
  WorkspaceScriptHealthSchema,
  WorkspaceScriptLifecycleSchema,
  WorkspaceScriptListResponseMessageSchema,
  WorkspaceScriptPayloadSchema,
  WorkspaceScriptStartResponseMessageSchema,
  WorkspaceScriptStopResponseMessageSchema,
  WorkspaceScriptTunnelCloseResponseSchema,
  WorkspaceScriptTunnelOpenResponseSchema,
  WorkspaceSetupProgressMessageSchema,
  WorkspaceSetupRunRequestSchema,
  WorkspaceSetupRunResponseMessageSchema,
  WorkspaceSetupSnapshotSchema,
  WorkspaceSetupStatusRequestSchema,
  WorkspaceSetupStatusResponseMessageSchema,
  WorkspaceUpdateMessageSchema,
} from "./domains/workspace-messages.js";

export {
  AgentModeSchema,
  AgentPermissionResponseSchema,
  AgentPermissionUpdateSchema,
  type AgentMode,
} from "./agent-schemas.js";

export {
  AgentAttachmentSchema,
  AgentAttachmentsSchema,
  ExternalResourceAttachmentMetadataSchema,
  ForgeChangeRequestAttachmentSchema,
  ForgeIssueAttachmentSchema,
  ReviewAttachmentCommentSchema,
  ReviewAttachmentContextLineSchema,
  ReviewAttachmentSchema,
  TextAttachmentSchema,
  UploadedFileAttachmentSchema,
  type AgentAttachment,
  type ExternalResourceAttachmentMetadata,
  type ForgeChangeRequestAttachment,
  type ForgeIssueAttachment,
  type ReviewAttachment,
  type ReviewAttachmentComment,
  type ReviewAttachmentContextLine,
  type TextAttachment,
  type UploadedFileAttachment,
} from "./agent-attachments.js";

export {
  BySpaceConfigRawSchema,
  BySpaceLifecycleCommandRawSchema,
  BySpaceMetadataGenerationEntrySchema,
  BySpaceMetadataGenerationSchema,
  BySpaceScriptEntryRawSchema,
  BySpaceWorktreeConfigRawSchema,
  type BySpaceConfigRaw,
  type BySpaceConfigRevision,
  type BySpaceMetadataGeneration,
  type BySpaceMetadataGenerationEntry,
  type BySpaceScriptEntryRaw,
  type ProjectConfigRpcError,
};

export const SessionInboundMessageSchema = z.discriminatedUnion("type", [
  FetchAgentsRequestMessageSchema,
  FetchAgentHistoryRequestMessageSchema,
  FetchRecentProviderSessionsRequestMessageSchema,
  FetchWorkspacesRequestMessageSchema,
  ProjectDiscoverRequestSchema,
  ProjectListRequestMessageSchema,
  FetchAgentRequestMessageSchema,
  DeleteAgentRequestMessageSchema,
  ArchiveAgentRequestMessageSchema,
  CloseItemsRequestMessageSchema,
  AgentMetadataUpdateRequestSchema,
  UpdateAgentRequestMessageSchema,
  ProjectRenameRequestSchema,
  ProjectIconSetRequestSchema,
  ProjectRemoveRequestSchema,
  ProjectRemovePreviewRequestSchema,
  ProjectRemoveCommitRequestSchema,
  WorkspaceMetadataPatchRequestSchema,
  WorkspacePinSetRequestSchema,
  WorkspaceLabelListRequestSchema,
  WorkspaceLabelAssignmentSetRequestSchema,
  WorkspaceLabelUpdateRequestSchema,
  WorkspaceLabelDeleteRequestSchema,
  WorkspaceLabelDeleteInspectRequestSchema,
  WorkspaceArchiveListRequestSchema,
  WorkspaceRecoveryInspectRequestSchema,
  WorkspaceRecoveryRestoreRequestSchema,
  SetChangeWatchRequestSchema,
  UpdateAgentSubscriptionRequestSchema,
  ReadAgentSubscriptionRequestSchema,
  AdmitAgentQueueRequestSchema,
  ListAgentQueueRequestSchema,
  WithdrawAgentQueueRequestSchema,
  PromoteAgentQueueRequestSchema,
  ReopenAgentQueueRequestSchema,
  SwitchAgentProviderRequestSchema,
  GetMessageDeliveryRequestSchema,
  SendAgentMessageRequestSchema,
  WaitForFinishRequestSchema,
  DaemonGetStatusRequestSchema,
  DaemonGetPairingOfferRequestSchema,
  AccessStatusGetRequestSchema,
  AccessPolicySetRequestSchema,
  AccessAccountsListRequestSchema,
  AccessAccountUpdateRequestSchema,
  AccessAccountAvatarSetRequestSchema,
  AccessAccountAvatarGetRequestSchema,
  AccessAccountRevokeRequestSchema,
  AccessAccountUpsertExternalRequestSchema,
  AccessSessionEvictRequestSchema,
  AccessSessionSetScopeRequestSchema,
  AccessCredentialRevokeRequestSchema,
  AccessInvitationCreateRequestSchema,
  AccessInvitationListRequestSchema,
  AccessInvitationRevokeRequestSchema,
  HostsListRequestSchema,
  HostsAddRequestSchema,
  HostsUpdateRequestSchema,
  HostsRemoveRequestSchema,
  HostsRouteOpenRequestSchema,
  HostsRouteFrameRequestSchema,
  HostsRouteCloseRequestSchema,
  HostsLinkOpenRequestSchema,
  HostsLinkAckSchema,
  NetworkTunnelCreateTicketRequestSchema,
  TunnelProvidersListRequestSchema,
  TunnelExposuresListRequestSchema,
  TunnelExposureOpenRequestSchema,
  TunnelExposureCloseRequestSchema,
  McpServerGetStatusRequestSchema,
  McpServerConfigureRequestSchema,
  McpServerAccessListRequestSchema,
  McpServerTokensCreateRequestSchema,
  McpServerCredentialsRevokeRequestSchema,
  McpServerApprovalsDecideRequestSchema,
  McpServerApprovalCodesCreateRequestSchema,
  DaemonAuthPasswordSetRequestSchema,
  DaemonTailscaleSetRequestSchema,
  DaemonClientsListRequestSchema,
  DaemonConfigReloadRequestSchema,
  DiagnosticsRequestSchema,
  AgentSkillsGetStatusRequestSchema,
  AgentSkillsReconcileRequestSchema,
  AgentSkillsUninstallRequestSchema,
  AgentSkillsSaveSelectionRequestSchema,
  GetDaemonConfigRequestMessageSchema,
  SetDaemonConfigRequestMessageSchema,
  ReadProjectConfigRequestMessageSchema,
  WriteProjectConfigRequestMessageSchema,
  CreateAgentRequestMessageSchema,
  ListProviderModelsRequestMessageSchema,
  ListProviderModesRequestMessageSchema,
  ListProviderFeaturesRequestMessageSchema,
  ListAvailableProvidersRequestMessageSchema,
  GetProvidersSnapshotRequestMessageSchema,
  RefreshProvidersSnapshotRequestMessageSchema,
  ProviderDiagnosticRequestMessageSchema,
  ProviderUsageListRequestMessageSchema,
  ProviderInstallationInspectRequestSchema,
  ProviderInstallationCheckRequestSchema,
  ProviderInstallationUpdateRequestSchema,
  ProviderInstallationGetUpdateRequestSchema,
  ProviderInstallationCancelUpdateRequestSchema,
  ResumeAgentRequestMessageSchema,
  ImportAgentRequestMessageSchema,
  RefreshAgentRequestMessageSchema,
  CancelAgentRequestMessageSchema,
  ShutdownServerRequestMessageSchema,
  RestartServerRequestMessageSchema,
  DaemonUpdateGetStateRequestMessageSchema,
  DaemonUpdateCheckRequestMessageSchema,
  DaemonUpdateInstallRequestMessageSchema,
  DaemonUpdateCheckAndInstallRequestMessageSchema,
  FetchAgentTimelineRequestMessageSchema,
  AgentTimelineListPromptsRequestMessageSchema,
  AgentTimelineSearchTextListRequestMessageSchema,
  AcpOnboardingPromptRequestMessageSchema,
  McpHubConfigGetRequestSchema,
  McpHubConfigSetRequestSchema,
  PiManageBackgroundTerminalRequestMessageSchema,
  ProviderSubagentListRequestMessageSchema,
  ProviderSubagentTimelineRequestMessageSchema,
  SetAgentTimelineSubscriptionRequestMessageSchema,
  AgentForkContextRequestMessageSchema,
  SetAgentModeRequestMessageSchema,
  SetAgentModelRequestMessageSchema,
  SetAgentThinkingRequestMessageSchema,
  SetAgentFeatureRequestMessageSchema,
  AgentProfileListRequestMessageSchema,
  AgentConfigApplyRequestMessageSchema,
  AgentHandoffResolveRequestMessageSchema,
  AgentRewindResolveRequestMessageSchema,
  AgentDetachRequestMessageSchema,
  AgentRewindRequestMessageSchema,
  AgentPermissionResponseMessageSchema,
  CheckoutStatusRequestSchema,
  SubscribeCheckoutDiffRequestSchema,
  UnsubscribeCheckoutDiffRequestSchema,
  CheckoutCommitRequestSchema,
  CheckoutMergeRequestSchema,
  CheckoutMergeFromBaseRequestSchema,
  CheckoutPullRequestSchema,
  CheckoutPushRequestSchema,
  CheckoutRefreshRequestSchema,
  CheckoutDiscardChangesRequestSchema,
  CheckoutPrCreateRequestSchema,
  CheckoutPrMergeRequestSchema,
  CheckoutForgeSetAutoMergeRequestSchema,
  CheckoutCommitsListRequestSchema,
  CheckoutWorktreesListRequestSchema,
  CheckoutCommitFileDiffRequestSchema,
  CheckoutForgeGetCheckDetailsRequestSchema,
  CheckoutPrStatusRequestSchema,
  PullRequestTimelineRequestSchema,
  CheckoutSwitchBranchRequestSchema,
  CheckoutRenameBranchRequestSchema,
  StashSaveRequestSchema,
  StashPopRequestSchema,
  StashListRequestSchema,
  ValidateBranchRequestSchema,
  BranchSuggestionsRequestSchema,
  ForgeSearchRequestSchema,
  DirectorySuggestionsRequestSchema,
  BySpaceWorktreeListRequestSchema,
  BySpaceWorktreeArchiveRequestSchema,
  CreateBySpaceWorktreeRequestSchema,
  WorkspaceSetupStatusRequestSchema,
  WorkspaceSetupRunRequestSchema,
  OpenProjectRequestSchema,
  ProjectDirectoryListRequestSchema,
  ProjectAddRequestSchema,
  ProjectCreateDirectoryRequestSchema,
  WorkspaceGithubSearchRepositoriesRequestSchema,
  ProjectGithubCloneRequestSchema,
  ArchiveWorkspaceRequestSchema,
  WorkspaceBaseGetRequestSchema,
  WorkspaceBaseSetRequestSchema,
  WorkspaceArchivePreviewRequestSchema,
  WorkspaceArchiveCommitRequestSchema,
  WorkspaceArchiveUndoRequestSchema,
  WorkspaceCreateRequestSchema,
  WorkspaceClearAttentionRequestSchema,
  WorkspaceMarkUnreadRequestSchema,
  FileExplorerRequestSchema,
  FileSubscribeRequestSchema,
  FileUnsubscribeRequestSchema,
  FileWriteRequestSchema,
  FileEntryCreateRequestSchema,
  FileEntryRenameRequestSchema,
  FileEntryDuplicateRequestSchema,
  FileEntryDeleteRequestSchema,
  ProjectIconGetRequestSchema,
  FileDownloadTokenRequestSchema,
  FileUploadRequestSchema,
  ClearAgentAttentionMessageSchema,
  ConnectionHeartbeatMessageSchema,
  PingMessageSchema,
  ListCommandsRequestSchema,
  RegisterPushTokenMessageSchema,
  PushUnregisterRequestSchema,
  ListTerminalsRequestSchema,
  SubscribeTerminalsRequestSchema,
  UnsubscribeTerminalsRequestSchema,
  CreateTerminalRequestSchema,
  RenameTerminalRequestSchema,
  TerminalShellDetectRequestSchema,
  WorkspaceScriptListRequestSchema,
  WorkspaceScriptStartRequestSchema,
  WorkspaceScriptStopRequestSchema,
  WorkspaceScriptTunnelOpenRequestSchema,
  WorkspaceScriptTunnelCloseRequestSchema,
  SubscribeTerminalRequestSchema,
  UnsubscribeTerminalRequestSchema,
  TerminalInputSchema,
  KillTerminalRequestSchema,
  CaptureTerminalRequestSchema,
  ScheduleCreateRequestSchema,
  ScheduleListRequestSchema,
  ScheduleInspectRequestSchema,
  ScheduleLogsRequestSchema,
  SchedulePauseRequestSchema,
  ScheduleResumeRequestSchema,
  ScheduleDeleteRequestSchema,
  ScheduleRunOnceRequestSchema,
  ScheduleUpdateRequestSchema,
  ChiefGetStatusRequestSchema,
  ChiefTriggerRequestSchema,
  ChiefInventoryListRequestSchema,
  ChiefInboxAckRequestSchema,
  ChiefInboxListRequestSchema,
  ChiefSessionListRequestSchema,
  ChiefSessionManageRequestSchema,
]);

export type SessionInboundMessage = z.infer<typeof SessionInboundMessageSchema>;

export const SessionOutboundMessageSchema = z.discriminatedUnion("type", [
  AgentSkillsGetStatusResponseSchema,
  AgentSkillsReconcileResponseSchema,
  AgentSkillsUninstallResponseSchema,
  AgentSkillsSaveSelectionResponseSchema,
  StatusMessageSchema,
  PongMessageSchema,
  PushRegisterResponseSchema,
  PushUnregisterResponseSchema,
  RpcErrorMessageSchema,
  AgentUpdateMessageSchema,
  WorkspaceUpdateMessageSchema,
  WorkspaceLabelListResponseSchema,
  WorkspaceLabelUpdateSchema,
  WorkspaceLabelAssignmentSetResponseSchema,
  WorkspaceLabelUpdateResponseSchema,
  WorkspaceLabelDeleteResponseSchema,
  WorkspaceLabelDeleteInspectResponseSchema,
  ProjectUpdateMessageSchema,
  ProjectDiscoverResponseSchema,
  ProjectListResponseMessageSchema,
  ScriptStatusUpdateMessageSchema,
  WorkspaceSetupProgressMessageSchema,
  WorkspaceSetupStatusResponseMessageSchema,
  WorkspaceSetupRunResponseMessageSchema,
  AgentStreamMessageSchema,
  FetchAgentsResponseMessageSchema,
  FetchAgentHistoryResponseMessageSchema,
  FetchRecentProviderSessionsResponseMessageSchema,
  FetchWorkspacesResponseMessageSchema,
  ProjectDirectoryListResponseSchema,
  ProjectAddResponseSchema,
  ProjectCreateDirectoryResponseSchema,
  OpenProjectResponseMessageSchema,
  WorkspaceGithubSearchRepositoriesResponseSchema,
  ProjectGithubCloneResponseSchema,
  WorkspaceScriptListResponseMessageSchema,
  WorkspaceScriptStartResponseMessageSchema,
  WorkspaceScriptStopResponseMessageSchema,
  WorkspaceScriptTunnelOpenResponseSchema,
  WorkspaceScriptTunnelCloseResponseSchema,
  ArchiveWorkspaceResponseMessageSchema,
  WorkspaceBaseGetResponseSchema,
  WorkspaceBaseSetResponseSchema,
  WorkspaceArchivePreviewResponseSchema,
  WorkspaceArchiveCommitResponseSchema,
  WorkspaceArchiveUndoResponseMessageSchema,
  FetchAgentResponseMessageSchema,
  FetchAgentTimelineResponseMessageSchema,
  AgentTimelineReplacementMessageSchema,
  AgentTimelineListPromptsResponseMessageSchema,
  AgentTimelineSearchTextListResponseMessageSchema,
  AcpOnboardingPromptResponseMessageSchema,
  McpHubConfigGetResponseSchema,
  McpHubConfigSetResponseSchema,
  PiManageBackgroundTerminalResponseMessageSchema,
  ProviderSubagentListResponseMessageSchema,
  ProviderSubagentTimelineResponseMessageSchema,
  ProviderSubagentUpdateMessageSchema,
  SetAgentTimelineSubscriptionResponseMessageSchema,
  AgentAttentionRequiredMessageSchema,
  AgentForkContextResponseMessageSchema,
  AgentCreateResponseSchema,
  AgentImportResponseSchema,
  AgentResumeResponseSchema,
  AgentRefreshResponseSchema,
  AgentArchiveResponseSchema,
  AgentDeleteResponseSchema,
  CancelAgentResponseMessageSchema,
  ClearAgentAttentionResponseMessageSchema,
  WorkspaceCreateResponseSchema,
  WorkspaceClearAttentionResponseSchema,
  WorkspaceMarkUnreadResponseSchema,
  SetChangeWatchResponseSchema,
  UpdateAgentSubscriptionResponseSchema,
  ReadAgentSubscriptionResponseSchema,
  AdmitAgentQueueResponseSchema,
  ListAgentQueueResponseSchema,
  WithdrawAgentQueueResponseSchema,
  PromoteAgentQueueResponseSchema,
  ReopenAgentQueueResponseSchema,
  SwitchAgentProviderResponseSchema,
  GetMessageDeliveryResponseSchema,
  SendAgentMessageResponseMessageSchema,
  DaemonGetStatusResponseSchema,
  DaemonGetPairingOfferResponseSchema,
  DaemonRestartResponseSchema,
  DaemonShutdownResponseSchema,
  AccessStatusGetResponseSchema,
  AccessPolicySetResponseSchema,
  AccessAccountsListResponseSchema,
  AccessAccountsChangedSchema,
  AccessAccountUpdateResponseSchema,
  AccessAccountAvatarSetResponseSchema,
  AccessAccountAvatarGetResponseSchema,
  AccessAccountRevokeResponseSchema,
  AccessAccountUpsertExternalResponseSchema,
  AccessSessionEvictResponseSchema,
  AccessSessionSetScopeResponseSchema,
  AccessCredentialRevokeResponseSchema,
  AccessInvitationCreateResponseSchema,
  AccessInvitationListResponseSchema,
  AccessInvitationRevokeResponseSchema,
  HostsListResponseSchema,
  HostsChangedSchema,
  HostsAddResponseSchema,
  HostsUpdateResponseSchema,
  HostsRemoveResponseSchema,
  HostsRouteOpenResponseSchema,
  HostsRouteFrameSchema,
  HostsRouteClosedSchema,
  HostsLinkOpenResponseSchema,
  NetworkTunnelCreateTicketResponseSchema,
  TunnelProvidersListResponseSchema,
  TunnelExposuresListResponseSchema,
  TunnelExposureChangedSchema,
  TunnelExposureOpenResponseSchema,
  TunnelExposureCloseResponseSchema,
  McpServerGetStatusResponseSchema,
  McpServerStatusChangedSchema,
  McpServerConfigureResponseSchema,
  McpServerAccessListResponseSchema,
  McpServerAccessChangedSchema,
  McpServerTokensCreateResponseSchema,
  McpServerCredentialsRevokeResponseSchema,
  McpServerApprovalsDecideResponseSchema,
  McpServerApprovalCodesCreateResponseSchema,
  DaemonAuthPasswordSetResponseSchema,
  DaemonTailscaleSetResponseSchema,
  DaemonClientsListResponseSchema,
  DaemonClientsChangedSchema,
  DaemonConfigReloadResponseSchema,
  DiagnosticsResponseSchema,
  GetDaemonConfigResponseMessageSchema,
  SetDaemonConfigResponseMessageSchema,
  ReadProjectConfigResponseMessageSchema,
  WriteProjectConfigResponseMessageSchema,
  SetAgentModeResponseMessageSchema,
  SetAgentModelResponseMessageSchema,
  SetAgentThinkingResponseMessageSchema,
  SetAgentFeatureResponseMessageSchema,
  AgentProfileListResponseMessageSchema,
  AgentConfigApplyResponseMessageSchema,
  AgentHandoffResolveResponseMessageSchema,
  AgentRewindResolveResponseMessageSchema,
  AgentDetachResponseMessageSchema,
  AgentRewindResponseMessageSchema,
  AgentMetadataUpdateResponseSchema,
  UpdateAgentResponseMessageSchema,
  ProjectRenameResponseSchema,
  ProjectIconSetResponseSchema,
  ProjectRemoveResponseSchema,
  ProjectRemovePreviewResponseSchema,
  ProjectRemoveCommitResponseSchema,
  WorkspaceMetadataPatchResponseSchema,
  WorkspacePinSetResponseSchema,
  WorkspaceArchiveListResponseSchema,
  WorkspaceRecoveryInspectResponseSchema,
  WorkspaceRecoveryRestoreResponseSchema,
  WaitForFinishResponseMessageSchema,
  AgentPermissionRequestMessageSchema,
  AgentPermissionResolvedMessageSchema,
  AgentPermissionRespondResultSchema,
  AgentDeletedMessageSchema,
  AgentArchivedMessageSchema,
  CloseItemsResponseSchema,
  CheckoutStatusResponseSchema,
  CheckoutStatusUpdateSchema,
  SubscribeCheckoutDiffResponseSchema,
  UnsubscribeCheckoutDiffResponseSchema,
  CheckoutDiffUpdateSchema,
  CheckoutCommitResponseSchema,
  CheckoutMergeResponseSchema,
  CheckoutMergeFromBaseResponseSchema,
  CheckoutPullResponseSchema,
  CheckoutPushResponseSchema,
  CheckoutRefreshResponseSchema,
  CheckoutDiscardChangesResponseSchema,
  CheckoutPrCreateResponseSchema,
  CheckoutPrMergeResponseSchema,
  CheckoutForgeSetAutoMergeResponseSchema,
  CheckoutCommitsListResponseSchema,
  CheckoutWorktreesListResponseSchema,
  CheckoutCommitFileDiffResponseSchema,
  CheckoutForgeGetCheckDetailsResponseSchema,
  CheckoutPrStatusResponseSchema,
  PullRequestTimelineResponseSchema,
  CheckoutSwitchBranchResponseSchema,
  CheckoutRenameBranchResponseSchema,
  StashSaveResponseSchema,
  StashPopResponseSchema,
  StashListResponseSchema,
  ValidateBranchResponseSchema,
  BranchSuggestionsResponseSchema,
  ForgeSearchResponseSchema,
  DirectorySuggestionsResponseSchema,
  BySpaceWorktreeListResponseSchema,
  BySpaceWorktreeArchiveResponseSchema,
  CreateBySpaceWorktreeResponseSchema,
  FileExplorerResponseSchema,
  FileSubscribeResponseSchema,
  FileUnsubscribeResponseSchema,
  FileWriteResponseSchema,
  FileEntryCreateResponseSchema,
  FileEntryRenameResponseSchema,
  FileEntryDuplicateResponseSchema,
  FileEntryDeleteResponseSchema,
  FileUpdateSchema,
  ProjectIconGetResponseSchema,
  FileDownloadTokenResponseSchema,
  FileUploadResponseSchema,
  ListProviderModelsResponseMessageSchema,
  ListProviderModesResponseMessageSchema,
  ListProviderFeaturesResponseMessageSchema,
  ListAvailableProvidersResponseSchema,
  GetProvidersSnapshotResponseMessageSchema,
  ProvidersSnapshotUpdateMessageSchema,
  RefreshProvidersSnapshotResponseMessageSchema,
  ProviderDiagnosticResponseMessageSchema,
  ProviderUsageListResponseMessageSchema,
  ProviderInstallationInspectResponseSchema,
  ProviderInstallationCheckResponseSchema,
  ProviderInstallationUpdateResponseSchema,
  ProviderInstallationGetUpdateResponseSchema,
  ProviderInstallationCancelUpdateResponseSchema,
  ListCommandsResponseSchema,
  ListTerminalsResponseSchema,
  TerminalListSubscribeResponseSchema,
  TerminalListUnsubscribeResponseSchema,
  TerminalsChangedSchema,
  CreateTerminalResponseSchema,
  RenameTerminalResponseSchema,
  TerminalShellDetectResponseSchema,
  SubscribeTerminalResponseSchema,
  TerminalUnsubscribeResponseSchema,
  TerminalInputResponseSchema,
  KillTerminalResponseSchema,
  CaptureTerminalResponseSchema,
  TerminalStreamExitSchema,
  TerminalAttentionRequiredSchema,
  ScheduleCreateResponseSchema,
  ScheduleListResponseSchema,
  ScheduleInspectResponseSchema,
  ScheduleLogsResponseSchema,
  SchedulePauseResponseSchema,
  ScheduleResumeResponseSchema,
  ScheduleDeleteResponseSchema,
  ScheduleRunOnceResponseSchema,
  ScheduleUpdateResponseSchema,
  DaemonUpdateProgressMessageSchema,
  DaemonUpdateGetStateResponseSchema,
  DaemonUpdateCheckResponseSchema,
  DaemonUpdateInstallResponseSchema,
  DaemonUpdateCheckAndInstallResponseSchema,
  ChiefGetStatusResponseSchema,
  ChiefTriggerResponseSchema,
  ChiefInventoryListResponseSchema,
  ChiefInboxAckResponseSchema,
  ChiefInboxListResponseSchema,
  ChiefSessionListResponseSchema,
  ChiefSessionManageResponseSchema,
  ChiefStatusUpdateMessageSchema,
]);

type RawSessionOutboundMessage = z.infer<typeof SessionOutboundMessageSchema>;
type RawSessionWebSocketMessage = z.infer<typeof WSOutboundMessageSchema>;

type NormalizeAgentUpdatePayload<P> = P extends { kind: "upsert"; agent: unknown }
  ? Omit<P, "agent"> & { agent: NormalizedAgentSnapshotPayload }
  : P;
type NormalizedAgentUpdatePayload = NormalizeAgentUpdatePayload<
  z.infer<typeof AgentUpdateMessageSchema>["payload"]
>;
type RawAgentDirectoryEntry = z.infer<
  typeof FetchAgentsResponseMessageSchema
>["payload"]["entries"][number];
type NormalizedAgentDirectoryEntry = Omit<RawAgentDirectoryEntry, "agent"> & {
  agent: NormalizedAgentSnapshotPayload;
};
type NormalizedFetchAgentsResponsePayload = Omit<
  z.infer<typeof FetchAgentsResponseMessageSchema>["payload"],
  "entries"
> & { entries: NormalizedAgentDirectoryEntry[] };
type NormalizedFetchAgentHistoryResponsePayload = Omit<
  z.infer<typeof FetchAgentHistoryResponseMessageSchema>["payload"],
  "entries"
> & { entries: NormalizedAgentDirectoryEntry[] };
type NormalizedFetchAgentResponsePayload = Omit<
  z.infer<typeof FetchAgentResponseMessageSchema>["payload"],
  "agent"
> & { agent: NormalizedAgentSnapshotPayload | null };
type NormalizedFetchAgentTimelineResponsePayload = Omit<
  z.infer<typeof FetchAgentTimelineResponseMessageSchema>["payload"],
  "agent"
> & { agent: NormalizedAgentSnapshotPayload | null };
type NormalizedCancelAgentResponsePayload = Omit<
  z.infer<typeof CancelAgentResponseMessageSchema>["payload"],
  "agent"
> & { agent: NormalizedAgentSnapshotPayload | null };
type NormalizedClearAgentAttentionResponsePayload = Omit<
  z.infer<typeof ClearAgentAttentionResponseMessageSchema>["payload"],
  "agents"
> & { agents: NormalizedAgentSnapshotPayload[] };
type RawAgentCreateResponsePayload = z.infer<typeof AgentCreateResponseSchema>["payload"];
type NormalizedAgentCreateResponsePayload = RawAgentCreateResponsePayload extends infer P
  ? P extends { status: "agent_created"; agent: unknown }
    ? Omit<P, "agent"> & { agent: NormalizedAgentSnapshotPayload }
    : P
  : never;
type RawAgentImportResponsePayload = z.infer<typeof AgentImportResponseSchema>["payload"];
type NormalizedAgentImportResponsePayload = RawAgentImportResponsePayload extends infer P
  ? P extends { status: "agent_resumed"; agent: unknown }
    ? Omit<P, "agent"> & { agent: NormalizedAgentSnapshotPayload }
    : P
  : never;
type RawAgentResumeResponsePayload = z.infer<typeof AgentResumeResponseSchema>["payload"];
type NormalizedAgentResumeResponsePayload = RawAgentResumeResponsePayload extends infer P
  ? P extends { status: "agent_resumed"; agent: unknown }
    ? Omit<P, "agent"> & { agent: NormalizedAgentSnapshotPayload }
    : P
  : never;
type NormalizedWaitForFinishResponsePayload = Omit<
  z.infer<typeof WaitForFinishResponseMessageSchema>["payload"],
  "final"
> & { final: NormalizedAgentSnapshotPayload | null };
type NormalizeWorkspaceUpdatePayload<P> = P extends { kind: "upsert"; workspace: unknown }
  ? Omit<P, "workspace"> & { workspace: NormalizedWorkspaceDescriptorPayload }
  : P;
type NormalizedWorkspaceUpdatePayload = NormalizeWorkspaceUpdatePayload<
  z.infer<typeof WorkspaceUpdateMessageSchema>["payload"]
>;
type RawOpenProjectPayload = z.infer<typeof OpenProjectResponseMessageSchema>["payload"];
type NormalizedOpenProjectPayload = Omit<RawOpenProjectPayload, "workspace" | "errorCode"> & {
  workspace: NormalizedWorkspaceDescriptorPayload | null;
  errorCode?: NormalizedProjectDirectoryErrorCode;
};
type RawProjectAddPayload = z.infer<typeof ProjectAddResponseSchema>["payload"];
type NormalizedProjectAddPayload = Omit<RawProjectAddPayload, "errorCode"> & {
  errorCode?: NormalizedProjectDirectoryErrorCode;
};
type RawWorkspaceCreatePayload = z.infer<typeof WorkspaceCreateResponseSchema>["payload"];
type NormalizedWorkspaceCreatePayload = Omit<RawWorkspaceCreatePayload, "workspace"> & {
  workspace: NormalizedWorkspaceDescriptorPayload | null;
};
type RawCreateBySpaceWorktreePayload = z.infer<
  typeof CreateBySpaceWorktreeResponseSchema
>["payload"];
type NormalizedCreateBySpaceWorktreePayload = Omit<RawCreateBySpaceWorktreePayload, "workspace"> & {
  workspace: NormalizedWorkspaceDescriptorPayload | null;
};
type RawListCommandsPayload = z.infer<typeof ListCommandsResponseSchema>["payload"];
type NormalizedListCommandsPayload = Omit<RawListCommandsPayload, "commands"> & {
  commands: NormalizedAgentSlashCommand[];
};
type RawTerminalInfo = z.infer<typeof ListTerminalsResponseSchema>["payload"]["terminals"][number];
type NormalizedTerminalInfo = Omit<RawTerminalInfo, "activity"> & {
  activity?: NormalizedTerminalActivity | null;
};
type RawChangedTerminalInfo = z.infer<
  typeof TerminalsChangedSchema
>["payload"]["terminals"][number];
type NormalizedChangedTerminalInfo = Omit<RawChangedTerminalInfo, "activity"> & {
  activity?: NormalizedTerminalActivity | null;
};
type RawCreatedTerminal = NonNullable<
  z.infer<typeof CreateTerminalResponseSchema>["payload"]["terminal"]
>;
type NormalizedCreatedTerminal = Omit<RawCreatedTerminal, "activity"> & {
  activity?: NormalizedTerminalActivity | null;
};
type RawGetDaemonConfigPayload = z.infer<typeof GetDaemonConfigResponseMessageSchema>["payload"];
type NormalizedGetDaemonConfigPayload = RawGetDaemonConfigPayload & {
  config: NormalizedMutableDaemonConfig;
};
type RawSetDaemonConfigPayload = z.infer<typeof SetDaemonConfigResponseMessageSchema>["payload"];
type NormalizedSetDaemonConfigPayload = RawSetDaemonConfigPayload & {
  config: NormalizedMutableDaemonConfig;
};
type RawReadProjectConfigPayload = z.infer<
  typeof ReadProjectConfigResponseMessageSchema
>["payload"];
type NormalizeReadProjectConfigPayload<P> = P extends { ok: true; config: infer C }
  ? Omit<P, "config"> & { config: C extends null ? null : BySpaceConfigRaw }
  : P;
type NormalizedReadProjectConfigPayload =
  NormalizeReadProjectConfigPayload<RawReadProjectConfigPayload>;
type RawWriteProjectConfigPayload = z.infer<
  typeof WriteProjectConfigResponseMessageSchema
>["payload"];
type NormalizeWriteProjectConfigPayload<P> = P extends { ok: true; config: unknown }
  ? Omit<P, "config"> & { config: BySpaceConfigRaw }
  : P;
type NormalizedWriteProjectConfigPayload =
  NormalizeWriteProjectConfigPayload<RawWriteProjectConfigPayload>;

export type SessionOutboundMessage = RawSessionOutboundMessage extends infer M
  ? M extends { type: "agent_update"; payload: unknown }
    ? Omit<M, "payload"> & { payload: NormalizedAgentUpdatePayload }
    : M extends { type: "agent.list.response"; payload: unknown }
      ? Omit<M, "payload"> & { payload: NormalizedFetchAgentsResponsePayload }
      : M extends { type: "agent.history.list.response"; payload: unknown }
        ? Omit<M, "payload"> & { payload: NormalizedFetchAgentHistoryResponsePayload }
        : M extends { type: "agent.get.response"; payload: unknown }
          ? Omit<M, "payload"> & { payload: NormalizedFetchAgentResponsePayload }
          : M extends { type: "agent.timeline.get.response"; payload: unknown }
            ? Omit<M, "payload"> & { payload: NormalizedFetchAgentTimelineResponsePayload }
            : M extends { type: "agent.cancel.response"; payload: unknown }
              ? Omit<M, "payload"> & { payload: NormalizedCancelAgentResponsePayload }
              : M extends { type: "agent.clear_attention.response"; payload: unknown }
                ? Omit<M, "payload"> & { payload: NormalizedClearAgentAttentionResponsePayload }
                : M extends { type: "agent.create.response"; payload: unknown }
                  ? Omit<M, "payload"> & { payload: NormalizedAgentCreateResponsePayload }
                  : M extends { type: "agent.import.response"; payload: unknown }
                    ? Omit<M, "payload"> & { payload: NormalizedAgentImportResponsePayload }
                    : M extends { type: "agent.resume.response"; payload: unknown }
                      ? Omit<M, "payload"> & { payload: NormalizedAgentResumeResponsePayload }
                      : M extends { type: "agent.wait_for_finish.response"; payload: unknown }
                        ? Omit<M, "payload"> & { payload: NormalizedWaitForFinishResponsePayload }
                        : M extends { type: "workspace_update"; payload: unknown }
                          ? Omit<M, "payload"> & { payload: NormalizedWorkspaceUpdatePayload }
                          : M extends { type: "workspace.list.response"; payload: unknown }
                            ? Omit<M, "payload"> & {
                                payload: NormalizedFetchWorkspacesResponsePayload;
                              }
                            : M extends { type: "project.remove.response"; payload: unknown }
                              ? Omit<M, "payload"> & {
                                  payload: NormalizedProjectRemoveResponsePayload;
                                }
                              : M extends { type: "project.open.response"; payload: unknown }
                                ? Omit<M, "payload"> & { payload: NormalizedOpenProjectPayload }
                                : M extends { type: "project.add.response"; payload: unknown }
                                  ? Omit<M, "payload"> & { payload: NormalizedProjectAddPayload }
                                  : M extends {
                                        type: "workspace.create.response";
                                        payload: unknown;
                                      }
                                    ? Omit<M, "payload"> & {
                                        payload: NormalizedWorkspaceCreatePayload;
                                      }
                                    : M extends {
                                          type: "workspace.worktree.create.response";
                                          payload: unknown;
                                        }
                                      ? Omit<M, "payload"> & {
                                          payload: NormalizedCreateBySpaceWorktreePayload;
                                        }
                                      : M extends {
                                            type: "project.directory.suggest.response";
                                            payload: unknown;
                                          }
                                        ? Omit<M, "payload"> & {
                                            payload: NormalizedDirectorySuggestionsResponsePayload;
                                          }
                                        : M extends {
                                              type: "checkout.pr.get_status.response";
                                              payload: unknown;
                                            }
                                          ? Omit<M, "payload"> & {
                                              payload: NormalizedCheckoutPrStatusPayload;
                                            }
                                          : M extends {
                                                type: "checkout_status_update";
                                                payload: unknown;
                                              }
                                            ? NormalizedCheckoutStatusUpdate
                                            : M extends {
                                                  type: "checkout.forge.get_check_details.response";
                                                  payload: unknown;
                                                }
                                              ? Omit<M, "payload"> & {
                                                  payload: NormalizedCheckoutForgeGetCheckDetailsResponsePayload;
                                                }
                                              : M extends {
                                                    type: "checkout.pr.timeline.get.response";
                                                  }
                                                ? NormalizedPullRequestTimelineResponse
                                                : M extends {
                                                      type: "agent.commands.list.response";
                                                      payload: unknown;
                                                    }
                                                  ? Omit<M, "payload"> & {
                                                      payload: NormalizedListCommandsPayload;
                                                    }
                                                  : M extends {
                                                        type:
                                                          | "terminal.list.response"
                                                          | "terminal.list.subscribe.response";
                                                        payload: unknown;
                                                      }
                                                    ? Omit<M, "payload"> & {
                                                        payload: Omit<
                                                          z.infer<
                                                            typeof ListTerminalsResponseSchema
                                                          >["payload"],
                                                          "terminals"
                                                        > & { terminals: NormalizedTerminalInfo[] };
                                                      }
                                                    : M extends {
                                                          type: "terminals_changed";
                                                          payload: unknown;
                                                        }
                                                      ? Omit<M, "payload"> & {
                                                          payload: Omit<
                                                            z.infer<
                                                              typeof TerminalsChangedSchema
                                                            >["payload"],
                                                            "terminals"
                                                          > & {
                                                            terminals: NormalizedChangedTerminalInfo[];
                                                          };
                                                        }
                                                      : M extends {
                                                            type: "terminal.create.response";
                                                            payload: unknown;
                                                          }
                                                        ? Omit<M, "payload"> & {
                                                            payload: Omit<
                                                              z.infer<
                                                                typeof CreateTerminalResponseSchema
                                                              >["payload"],
                                                              "terminal"
                                                            > & {
                                                              terminal: NormalizedCreatedTerminal | null;
                                                            };
                                                          }
                                                        : M extends {
                                                              type: "daemon.config.get.response";
                                                              payload: unknown;
                                                            }
                                                          ? Omit<M, "payload"> & {
                                                              payload: NormalizedGetDaemonConfigPayload;
                                                            }
                                                          : M extends {
                                                                type: "daemon.config.set.response";
                                                                payload: unknown;
                                                              }
                                                            ? Omit<M, "payload"> & {
                                                                payload: NormalizedSetDaemonConfigPayload;
                                                              }
                                                            : M extends {
                                                                  type: "project.config.read.response";
                                                                  payload: unknown;
                                                                }
                                                              ? Omit<M, "payload"> & {
                                                                  payload: NormalizedReadProjectConfigPayload;
                                                                }
                                                              : M extends {
                                                                    type: "project.config.write.response";
                                                                    payload: unknown;
                                                                  }
                                                                ? Omit<M, "payload"> & {
                                                                    payload: NormalizedWriteProjectConfigPayload;
                                                                  }
                                                                : M
  : never;

export type SessionOutboundMessageRaw = RawSessionOutboundMessage;

export type WSOutboundMessage = RawSessionWebSocketMessage extends infer M
  ? M extends { type: "session"; message: unknown }
    ? Omit<M, "message"> & { message: SessionOutboundMessage }
    : M
  : never;

export type WSOutboundMessageRaw = RawSessionWebSocketMessage;

// Type exports for individual message types
export type AgentStreamMessage = z.infer<typeof AgentStreamMessageSchema>;

export type {
  AgentConfigApplyRequestMessage,
  AgentConfigApplyResponseMessage,
  AgentDeletedMessage,
  AgentDetachRequestMessage,
  AgentDetachResponseMessage,
  AgentForkContextRequestMessage,
  AgentForkContextResponseMessage,
  AgentHandoffResolveRequestMessage,
  AgentRewindResolveRequestMessage,
  AgentHandoffResolveResponseMessage,
  AgentRewindResolveResponseMessage,
  AgentPermissionRequestMessage,
  AgentPermissionResolvedMessage,
  AgentPermissionResponseMessage,
  AgentRewindResponseMessage,
  AgentTimelineListPromptsResponseMessage,
  ClearAgentAttentionMessage,
  CloseItemsResponse,
  CreateAgentRequestMessage,
  DeleteAgentRequestMessage,
  FetchAgentHistoryRequestMessage,
  FetchAgentRequestMessage,
  FetchAgentsRequestMessage,
  FetchRecentProviderSessionsRequestMessage,
  FetchRecentProviderSessionsResponseMessage,
  GetProvidersSnapshotRequestMessage,
  ListAvailableProvidersRequestMessage,
  ListProviderModelsRequestMessage,
  ListProviderModesRequestMessage,
  ProviderDiagnosticRequestMessage,
  ProviderUsageListRequestMessage,
  RefreshProvidersSnapshotRequestMessage,
  RestartServerRequestMessage,
  ResumeAgentRequestMessage,
  SendAgentMessageRequest,
  SendAgentMessageResponseMessage,
  SetAgentFeatureRequestMessage,
  SetAgentFeatureResponseMessage,
  SetAgentModeRequestMessage,
  SetAgentModeResponseMessage,
  SetAgentModelRequestMessage,
  SetAgentModelResponseMessage,
  SetAgentThinkingRequestMessage,
  SetAgentThinkingResponseMessage,
  ShutdownServerRequestMessage,
  UpdateAgentRequestMessage,
  UpdateAgentResponseMessage,
  WaitForFinishRequest,
} from "./generated/domains/agent-messages.gen.js";
export type {
  BranchSuggestionsRequest,
  BranchSuggestionsResponse,
  CheckoutCommit,
  CheckoutCommitFile,
  CheckoutCommitFileDiffRequest,
  CheckoutCommitFileDiffResponse,
  CheckoutCommitRequest,
  CheckoutCommitResponse,
  CheckoutCommitsListRequest,
  CheckoutCommitsListResponse,
  CheckoutDiffUpdate,
  CheckoutDiscardChangesRequest,
  CheckoutDiscardChangesResponse,
  CheckoutForgeGetCheckDetailsRequest,
  CheckoutForgeSetAutoMergeRequest,
  CheckoutForgeSetAutoMergeResponse,
  CheckoutMergeFromBaseRequest,
  CheckoutMergeFromBaseResponse,
  CheckoutMergeRequest,
  CheckoutMergeResponse,
  CheckoutPipelineJob,
  CheckoutPrCreateRequest,
  CheckoutPrCreateResponse,
  CheckoutPrMergeRequest,
  CheckoutPrMergeResponse,
  CheckoutPrStatusRequest,
  CheckoutPullRequest,
  CheckoutPullResponse,
  CheckoutPushRequest,
  CheckoutPushResponse,
  CheckoutRefreshRequest,
  CheckoutRefreshResponse,
  CheckoutRenameBranchRequest,
  CheckoutRenameBranchResponse,
  CheckoutStatusRequest,
  CheckoutStatusResponse,
  CheckoutSwitchBranchRequest,
  CheckoutSwitchBranchResponse,
  CheckoutWorktree,
  CheckoutWorktreesListRequest,
  CheckoutWorktreesListResponse,
  ForgeSearchRequest,
  ForgeSearchResponse,
  ParsedDiffFile,
  PullRequestTimelineRequest,
  StashEntry,
  StashListRequest,
  StashListResponse,
  StashPopRequest,
  StashPopResponse,
  StashSaveRequest,
  StashSaveResponse,
  SubscribeCheckoutDiffRequest,
  SubscribeCheckoutDiffResponse,
  UnsubscribeCheckoutDiffRequest,
  ValidateBranchRequest,
  ValidateBranchResponse,
} from "./generated/domains/checkout-messages.gen.js";
export type {
  ChiefGetStatusRequest,
  ChiefGetStatusResponse,
  ChiefInboxAckRequest,
  ChiefInboxAckResponse,
  ChiefInboxListRequest,
  ChiefInboxListResponse,
  ChiefInventoryListRequest,
  ChiefInventoryListResponse,
  ChiefSessionListRequest,
  ChiefSessionListResponse,
  ChiefSessionManageRequest,
  ChiefSessionManageResponse,
  ChiefStatusUpdateMessage,
  ChiefTriggerRequest,
  ChiefTriggerResponse,
} from "./generated/domains/chief-messages.gen.js";
export type {
  ConnectionHeartbeatMessage,
  DaemonAuthPasswordSetResponse,
  DaemonClientsChanged,
  DaemonClientsListResponse,
  DaemonConfigReloadResponse,
  DaemonGetPairingOfferResponse,
  DaemonGetStatusResponse,
  DaemonTailscaleSetRequest,
  DiagnosticsResponse,
  PushUnregisterRequest,
  PushUnregisterResponse,
  RegisterPushTokenMessage,
  RpcErrorMessage,
  StatusMessage,
} from "./generated/domains/daemon-messages.gen.js";
export type {
  FileDownloadTokenRequest,
  FileDownloadTokenResponse,
  FileEntryCreateRequest,
  FileEntryCreateResponse,
  FileEntryDeleteRequest,
  FileEntryDeleteResponse,
  FileEntryDuplicateRequest,
  FileEntryDuplicateResponse,
  FileEntryRenameRequest,
  FileEntryRenameResponse,
  FileExplorerRequest,
  FileExplorerResponse,
  FileSubscribeRequest,
  FileSubscribeResponse,
  FileUnsubscribeRequest,
  FileUnsubscribeResponse,
  FileUpdate,
  FileUploadRequest,
  FileUploadResponse,
  FileVersion,
  FileWriteRequest,
  FileWriteResponse,
  FileWriteResult,
  ProjectIcon,
  ProjectIconGetRequest,
  ProjectIconGetResponse,
} from "./generated/domains/file-messages.gen.js";
export type {
  GetProvidersSnapshotResponseMessage,
  ListAvailableProvidersResponse,
  ListCommandsRequest,
  ListCommandsResponse,
  ListProviderFeaturesRequestMessage,
  ListProviderFeaturesResponseMessage,
  ListProviderModelsResponseMessage,
  ListProviderModesResponseMessage,
  ProviderDiagnosticResponseMessage,
  ProvidersSnapshotUpdateMessage,
  RefreshProvidersSnapshotResponseMessage,
} from "./generated/domains/provider-messages.gen.js";
export type {
  ScheduleCreateRequest,
  ScheduleCreateResponse,
  ScheduleDeleteRequest,
  ScheduleDeleteResponse,
  ScheduleInspectRequest,
  ScheduleInspectResponse,
  ScheduleListRequest,
  ScheduleListResponse,
  ScheduleLogsRequest,
  ScheduleLogsResponse,
  SchedulePauseRequest,
  SchedulePauseResponse,
  ScheduleResumeRequest,
  ScheduleResumeResponse,
  ScheduleRunOnceRequest,
  ScheduleRunOnceResponse,
  ScheduleUpdateRequest,
  ScheduleUpdateResponse,
} from "./generated/domains/schedule-rpc.gen.js";
export type {
  CaptureTerminalRequest,
  CaptureTerminalResponse,
  CreateTerminalRequest,
  KillTerminalRequest,
  KillTerminalResponse,
  ListTerminalsRequest,
  RenameTerminalRequest,
  RenameTerminalResponse,
  SubscribeTerminalRequest,
  SubscribeTerminalResponse,
  SubscribeTerminalsRequest,
  TerminalInput,
  TerminalShellDetectRequest,
  TerminalShellDetectResponse,
  TerminalStreamExit,
  UnsubscribeTerminalRequest,
  UnsubscribeTerminalsRequest,
  WorkspaceScriptListRequest,
  WorkspaceScriptStartRequest,
  WorkspaceScriptStopRequest,
  WorkspaceScriptTunnelCloseRequest,
  WorkspaceScriptTunnelOpenRequest,
} from "./generated/domains/terminal-messages.gen.js";
export type {
  ArchiveWorkspaceRequest,
  ArchiveWorkspaceResponseMessage,
  BySpaceWorktreeArchiveRequest,
  BySpaceWorktreeArchiveResponse,
  BySpaceWorktreeListRequest,
  BySpaceWorktreeListResponse,
  ChangeRequestCheckoutSource,
  CreateBySpaceWorktreeRequest,
  DirectorySuggestionsRequest,
  FetchWorkspacesRequestMessage,
  FirstAgentContext,
  GithubRepository,
  OpenProjectRequest,
  ProjectAddRequest,
  ProjectAddResponse,
  ProjectCreateDirectoryRequest,
  ProjectCreateDirectoryResponse,
  ProjectGithubCloneProtocol,
  ProjectGithubCloneRequest,
  ProjectGithubCloneResponse,
  ProjectIconSetRequest,
  ProjectIconSetResponse,
  ProjectIconSource,
  ProjectListRequestMessage,
  ProjectListResponseMessage,
  ProjectRemoveRequest,
  ProjectRenameRequest,
  ProjectRenameResponse,
  ProjectRenameResponsePayload,
  ScriptStatusUpdateMessage,
  WorkspaceClearAttentionRequest,
  WorkspaceCreateRequest,
  WorkspaceCreateResponse,
  WorkspaceGithubSearchRepositoriesRequest,
  WorkspaceGithubSearchRepositoriesResponse,
  WorkspaceMarkUnreadRequest,
  WorkspaceMetadataPatchRequest,
  WorkspaceMetadataPatchResponse,
  WorkspacePinSetRequest,
  WorkspacePinSetResponse,
  WorkspacePinSetResponsePayload,
  WorkspaceProjectDescriptorPayload,
  WorkspaceRecoveryInspectRequest,
  WorkspaceRecoveryInspectResponse,
  WorkspaceRecoveryRestoreRequest,
  WorkspaceRecoveryRestoreResponse,
  WorkspaceRecoveryState,
  WorkspaceScriptHealth,
  WorkspaceScriptLifecycle,
  WorkspaceScriptListResponseMessage,
  WorkspaceScriptPayload,
  WorkspaceScriptStartResponseMessage,
  WorkspaceScriptStopResponseMessage,
  WorkspaceSetupProgressMessage,
  WorkspaceSetupRunRequest,
  WorkspaceSetupRunResponseMessage,
  WorkspaceSetupSnapshot,
  WorkspaceSetupStatusRequest,
  WorkspaceSetupStatusResponseMessage,
  WorkspaceStateBucket,
} from "./generated/domains/workspace-messages.gen.js";

export type AgentUpdateMessage = Extract<SessionOutboundMessage, { type: "agent_update" }>;

export type WorkspaceDescriptorPayload = NormalizedWorkspaceDescriptorPayload;

export type FetchAgentsResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.list.response" }
>;

export type FetchAgentHistoryResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.history.list.response" }
>;

export type FetchWorkspacesResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "workspace.list.response" }
>;

export type OpenProjectResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "project.open.response" }
>;

export type FetchAgentResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.get.response" }
>;

export type FetchAgentTimelineResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.timeline.get.response" }
>;

export type CancelAgentResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.cancel.response" }
>;

export type ProjectRemoveResponse = Extract<
  SessionOutboundMessage,
  { type: "project.remove.response" }
>;

export type ProjectRemoveResponsePayload = NormalizedProjectRemoveResponsePayload;

export type WaitForFinishResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.wait_for_finish.response" }
>;

// Type exports for inbound message types

export type CheckoutStatusUpdate = NormalizedCheckoutStatusUpdate;

export type CheckoutPrMergeMethod = z.infer<typeof CheckoutPrMergeRequestSchema>["mergeMethod"];

export type CheckoutCheckDetails = NormalizedCheckoutCheckDetails;

export type CheckoutGithubCheckDetails = NormalizedCheckoutCheckDetails;

export type CheckoutPipeline = NormalizedCheckoutPipeline;

export type CheckoutPipelineStage = NormalizedCheckoutPipelineStage;

export type CheckoutForgeGetCheckDetailsResponse = Extract<
  SessionOutboundMessage,
  { type: "checkout.forge.get_check_details.response" }
>;

export type PullRequestMergeable = NormalizedCheckoutPrStatus["mergeable"];

export type CheckoutPrStatusResponse = Extract<
  SessionOutboundMessage,
  { type: "checkout.pr.get_status.response" }
>;

export type PullRequestTimelineItem = NormalizedPullRequestTimelineItem;

export type PullRequestTimelineResponse = NormalizedPullRequestTimelineResponse;

export type ForgeSearchItem = z.infer<typeof ForgeSearchItemSchema>;

export type { ForgeSearchKind } from "./generated/domains/checkout-messages.gen.js";

export type DirectorySuggestionsResponse = Extract<
  SessionOutboundMessage,
  { type: "project.directory.suggest.response" }
>;

export type ProjectCreateDirectoryErrorCode = z.infer<typeof ProjectCreateDirectoryErrorCodeSchema>;

export type ClearAgentAttentionResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.clear_attention.response" }
>;

// Terminal message types

export type ListTerminalsResponse = Extract<
  SessionOutboundMessage,
  { type: "terminal.list.response" }
>;

export type TerminalsChanged = Extract<SessionOutboundMessage, { type: "terminals_changed" }>;

export type CreateTerminalResponse = Extract<
  SessionOutboundMessage,
  { type: "terminal.create.response" }
>;

export type TerminalCell = z.infer<typeof TerminalCellSchema>;

export type TerminalCursorStyle = z.infer<typeof TerminalCursorStyleSchema>;

export type TerminalCursor = z.infer<typeof TerminalCursorSchema>;

export type TerminalState = z.infer<typeof TerminalStateSchema>;

export type CloseItemsRequest = z.infer<typeof CloseItemsRequestMessageSchema>;

// ============================================================================
// WebSocket Level Messages (wraps session messages)
// ============================================================================

// WebSocket-only messages (not session messages)
export const WSPingMessageSchema = z.object({
  type: z.literal("ping"),
});

export const WSPongMessageSchema = z.object({
  type: z.literal("pong"),
});

export const WSClientTypeSchema = z.enum(["mobile", "browser", "cli", "mcp"]);

export type WSClientType = z.infer<typeof WSClientTypeSchema>;

export const HelloAuthSchema = z.discriminatedUnion("kind", [
  z.object({ kind: z.literal("password"), password: z.string() }),
  z.object({ kind: z.literal("agentCredential"), token: z.string() }),
]);

export type HelloAuth = z.infer<typeof HelloAuthSchema>;

export const HelloClientPlatformSchema = z.enum([
  "macos",
  "linux",
  "windows",
  "ios",
  "android",
  "web",
  "unknown",
]);

export const HelloClientInfoSchema = z.object({
  name: z.string().max(128).optional(),
  platform: HelloClientPlatformSchema.optional(),
  appKind: z.string().max(32).optional(),
  osName: z.string().max(48).optional(),
  osVersion: z.string().max(48).optional(),
  deviceModel: z.string().max(96).optional(),
  browserName: z.string().max(48).optional(),
});

export type HelloClientInfo = z.infer<typeof HelloClientInfoSchema>;

export const HelloDeviceSchema = z.object({
  alg: z.literal("ed25519"),
  publicKeyB64: z.string(),
  label: z.string().max(128).optional(),
});

export type HelloDevice = z.infer<typeof HelloDeviceSchema>;

export const HelloCapabilitiesSchema = z
  .object({
    deviceAuth: z.boolean().optional(),
  })
  .passthrough();

export const WSHelloMessageSchema = z.object({
  type: z.literal("hello"),
  clientId: z.string().min(1),
  clientType: WSClientTypeSchema.optional().default("browser"),
  protocolVersion: z.number().int(),
  appVersion: z.string().optional(),
  clientInfo: HelloClientInfoSchema.optional(),
  auth: HelloAuthSchema.optional(),
  device: HelloDeviceSchema.optional(),
  capabilities: HelloCapabilitiesSchema.optional(),
  sessionPermissions: z.array(DaemonPermissionSchema).optional(),
  routed: z.boolean().optional(),
  hostLink: z.boolean().optional(),
  producer: z
    .object({ serverId: z.string().min(1).max(256), sourceId: z.string().min(1).max(1024) })
    .optional(),
});

export const KNOWN_HELLO_REJECTED_REASONS = [
  "password_required",
  "incorrect_password",
  "incompatible_protocol",
  "auth_required",
  "invalid_credential",
  "invalid_invite",
  "invite_expired",
  "account_revoked",
] as const;

export type KnownHelloRejectedReason = (typeof KNOWN_HELLO_REJECTED_REASONS)[number];

export const HELLO_REJECTED_ACTION_URL_MAX = 2048;

export const HELLO_REJECTED_ACTION_LABEL_MAX = 120;

export const HelloRejectedOpenUrlActionSchema = z.object({
  type: z.literal("open_url"),
  url: z.string().min(1).max(HELLO_REJECTED_ACTION_URL_MAX),
  label: z.string().min(1).max(HELLO_REJECTED_ACTION_LABEL_MAX).optional(),
});

export const HelloRejectedActionSchema = HelloRejectedOpenUrlActionSchema;

export type HelloRejectedOpenUrlAction = z.infer<typeof HelloRejectedOpenUrlActionSchema>;

export type HelloRejectedAction = z.infer<typeof HelloRejectedActionSchema>;

export const WSHelloRejectedMessageSchema = z.object({
  type: z.literal("hello.rejected"),
  reason: z.string().min(1),
  accepts: z.array(z.string().min(1)).optional(),
  message: z.string().optional(),
  action: HelloRejectedActionSchema.optional(),
});

export type WSHelloRejectedMessage = z.infer<typeof WSHelloRejectedMessageSchema>;

export const WSTunnelHelloMessageSchema = z.object({
  type: z.literal("tunnel_hello"),
  ticket: z.string().min(1),
});

export const WSTunnelReadyMessageSchema = z.object({
  type: z.literal("tunnel_ready"),
  maxFramePayloadBytes: z.number().int().positive(),
  initialStreamWindowBytes: z.number().int().positive(),
  initialConnectionWindowBytes: z.number().int().positive(),
});

export const WSTunnelErrorMessageSchema = z.object({
  type: z.literal("tunnel_error"),
  code: z.string().min(1),
  message: z.string(),
});

export const WSHelloChallengeMessageSchema = z.object({
  type: z.literal("hello.challenge"),
  nonce: z.string(),
  daemonPublicKeyB64: z.string(),
  serverId: z.string().optional(),
});

export type WSHelloChallengeMessage = z.infer<typeof WSHelloChallengeMessageSchema>;

export const WSHelloProofMessageSchema = z.object({
  type: z.literal("hello.proof"),
  alg: z.literal("ed25519"),
  signatureB64: z.string(),
});

export type WSHelloProofMessage = z.infer<typeof WSHelloProofMessageSchema>;

// Wrapped session message
export const WSSessionInboundSchema = z.object({
  type: z.literal("session"),
  message: SessionInboundMessageSchema,
});

export const WSSessionOutboundSchema = z.object({
  type: z.literal("session"),
  message: SessionOutboundMessageSchema,
});

// Complete WebSocket message schemas
export const WSInboundMessageSchema = z.discriminatedUnion("type", [
  WSPingMessageSchema,
  WSHelloMessageSchema,
  WSHelloProofMessageSchema,
  WSTunnelHelloMessageSchema,
  WSSessionInboundSchema,
]);

export const WSOutboundMessageSchema = z.discriminatedUnion("type", [
  WSPongMessageSchema,
  WSHelloChallengeMessageSchema,
  WSHelloRejectedMessageSchema,
  WSTunnelReadyMessageSchema,
  WSTunnelErrorMessageSchema,
  WSSessionOutboundSchema,
]);

export type WSInboundMessage = z.infer<typeof WSInboundMessageSchema>;

export type WSHelloMessage = z.infer<typeof WSHelloMessageSchema>;

// ============================================================================
// Helper functions for message conversion
// ============================================================================

type RawStatusPayload = z.infer<typeof StatusMessageSchema>["payload"];
function normalizeStatusPayload(payload: RawStatusPayload): RawStatusPayload {
  if (payload.status === "agent_created" || payload.status === "agent_resumed") {
    const agent = payload.agent;
    if (agent && typeof agent === "object" && !Array.isArray(agent)) {
      return {
        ...payload,
        agent: normalizeAgentSnapshotPayload(
          agent as Parameters<typeof normalizeAgentSnapshotPayload>[0],
        ),
      };
    }
  }
  if (payload.status === "daemon_config_changed") {
    const config = payload.config;
    if (config && typeof config === "object" && !Array.isArray(config)) {
      return {
        ...payload,
        config: normalizeMutableDaemonConfig(
          config as Parameters<typeof normalizeMutableDaemonConfig>[0],
        ),
      };
    }
  }
  return payload;
}

type AgentOutboundRaw = Extract<
  RawSessionOutboundMessage,
  {
    type:
      | "agent_update"
      | "agent.list.response"
      | "agent.history.list.response"
      | "agent.get.response"
      | "agent.timeline.get.response"
      | "agent.cancel.response"
      | "agent.clear_attention.response"
      | "agent.create.response"
      | "agent.import.response"
      | "agent.resume.response"
      | "agent.wait_for_finish.response";
  }
>;
const AGENT_OUTBOUND_TYPES = new Set<RawSessionOutboundMessage["type"]>([
  "agent_update",
  "agent.list.response",
  "agent.history.list.response",
  "agent.get.response",
  "agent.timeline.get.response",
  "agent.cancel.response",
  "agent.clear_attention.response",
  "agent.create.response",
  "agent.import.response",
  "agent.resume.response",
  "agent.wait_for_finish.response",
]);
function normalizeAgentOutboundMessage(raw: AgentOutboundRaw): SessionOutboundMessage {
  switch (raw.type) {
    case "agent_update":
      if (raw.payload.kind !== "upsert") return raw as SessionOutboundMessage;
      return {
        ...raw,
        payload: {
          ...raw.payload,
          agent: normalizeAgentSnapshotPayload(raw.payload.agent),
        },
      };
    case "agent.list.response":
    case "agent.history.list.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          entries: raw.payload.entries.map((entry) => ({
            ...entry,
            agent: normalizeAgentSnapshotPayload(entry.agent),
          })),
        },
      };
    case "agent.get.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          agent: normalizeAgentSnapshotPayloadOrNull(raw.payload.agent),
        },
      };
    case "agent.timeline.get.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          agent: normalizeAgentSnapshotPayloadOrNull(raw.payload.agent),
        },
      };
    case "agent.cancel.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          agent: normalizeAgentSnapshotPayloadOrNull(raw.payload.agent),
        },
      };
    case "agent.clear_attention.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          agents: raw.payload.agents.map(normalizeAgentSnapshotPayload),
        },
      };
    case "agent.create.response":
      if (raw.payload.status !== "agent_created") return raw as SessionOutboundMessage;
      return {
        ...raw,
        payload: {
          ...raw.payload,
          agent: normalizeAgentSnapshotPayload(raw.payload.agent),
        },
      };
    case "agent.import.response":
    case "agent.resume.response":
      if (raw.payload.status !== "agent_resumed") return raw as SessionOutboundMessage;
      return {
        ...raw,
        payload: {
          ...raw.payload,
          agent: normalizeAgentSnapshotPayload(raw.payload.agent),
        },
      };
    case "agent.wait_for_finish.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          final: normalizeAgentSnapshotPayloadOrNull(raw.payload.final),
        },
      };
  }
}

type WorkspaceOutboundRaw = Extract<
  RawSessionOutboundMessage,
  {
    type:
      | "workspace_update"
      | "workspace.create.response"
      | "workspace.worktree.create.response"
      | "workspace.list.response"
      | "project.open.response"
      | "project.add.response"
      | "project.remove.response"
      | "project.directory.suggest.response";
  }
>;
const WORKSPACE_OUTBOUND_TYPES = new Set<RawSessionOutboundMessage["type"]>([
  "workspace_update",
  "workspace.create.response",
  "workspace.worktree.create.response",
  "workspace.list.response",
  "project.open.response",
  "project.add.response",
  "project.remove.response",
  "project.directory.suggest.response",
]);
function normalizeWorkspaceOutboundMessage(raw: WorkspaceOutboundRaw): SessionOutboundMessage {
  switch (raw.type) {
    case "workspace_update":
      if (raw.payload.kind !== "upsert") return raw as SessionOutboundMessage;
      return {
        ...raw,
        payload: {
          ...raw.payload,
          workspace: normalizeWorkspaceDescriptorPayload(raw.payload.workspace),
        },
      };
    case "workspace.create.response":
    case "workspace.worktree.create.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          workspace: raw.payload.workspace
            ? normalizeWorkspaceDescriptorPayload(raw.payload.workspace)
            : null,
        },
      };
    case "workspace.list.response":
      return {
        ...raw,
        payload: normalizeFetchWorkspacesResponsePayload(raw.payload),
      };
    case "project.open.response": {
      const { workspace, errorCode, ...payload } = raw.payload;
      return {
        ...raw,
        payload: {
          ...payload,
          workspace: workspace ? normalizeWorkspaceDescriptorPayload(workspace) : null,
          ...(errorCode === undefined
            ? {}
            : { errorCode: normalizeProjectDirectoryErrorCode(errorCode) }),
        },
      };
    }
    case "project.add.response": {
      const { errorCode, ...payload } = raw.payload;
      return {
        ...raw,
        payload: {
          ...payload,
          ...(errorCode === undefined
            ? {}
            : { errorCode: normalizeProjectDirectoryErrorCode(errorCode) }),
        },
      };
    }
    case "project.remove.response":
      return {
        ...raw,
        payload: normalizeProjectRemoveResponsePayload(raw.payload),
      };
    case "project.directory.suggest.response":
      return {
        ...raw,
        payload: normalizeDirectorySuggestionsResponsePayload(raw.payload),
      };
  }
}

type CheckoutOutboundRaw = Extract<
  RawSessionOutboundMessage,
  {
    type:
      | "checkout.pr.get_status.response"
      | "checkout_status_update"
      | "checkout.forge.get_check_details.response"
      | "checkout.pr.timeline.get.response";
  }
>;
const CHECKOUT_OUTBOUND_TYPES = new Set<RawSessionOutboundMessage["type"]>([
  "checkout.pr.get_status.response",
  "checkout_status_update",
  "checkout.forge.get_check_details.response",
  "checkout.pr.timeline.get.response",
]);
function normalizeCheckoutOutboundMessage(raw: CheckoutOutboundRaw): SessionOutboundMessage {
  switch (raw.type) {
    case "checkout.pr.get_status.response":
      return {
        ...raw,
        payload: normalizeCheckoutPrStatusPayload(raw.payload),
      };
    case "checkout_status_update":
      return normalizeCheckoutStatusUpdate(raw);
    case "checkout.forge.get_check_details.response":
      return {
        ...raw,
        payload: normalizeCheckoutForgeGetCheckDetailsResponsePayload(raw.payload),
      };
    case "checkout.pr.timeline.get.response":
      return normalizePullRequestTimelineResponse(
        raw as Parameters<typeof normalizePullRequestTimelineResponse>[0],
      );
  }
}

type TerminalOutboundRaw = Extract<
  RawSessionOutboundMessage,
  {
    type:
      | "agent.commands.list.response"
      | "terminal.list.response"
      | "terminal.list.subscribe.response"
      | "terminals_changed"
      | "terminal.create.response";
  }
>;
const TERMINAL_OUTBOUND_TYPES = new Set<RawSessionOutboundMessage["type"]>([
  "agent.commands.list.response",
  "terminal.list.response",
  "terminal.list.subscribe.response",
  "terminals_changed",
  "terminal.create.response",
]);
function normalizeTerminalOutboundMessage(raw: TerminalOutboundRaw): SessionOutboundMessage {
  switch (raw.type) {
    case "agent.commands.list.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          commands: raw.payload.commands.map(normalizeAgentSlashCommand),
        },
      };
    case "terminal.list.response":
    case "terminal.list.subscribe.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          terminals: raw.payload.terminals.map(normalizeTerminalInfoFields),
        },
      };
    case "terminals_changed":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          terminals: raw.payload.terminals.map(normalizeTerminalInfoFields),
        },
      };
    case "terminal.create.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          terminal: raw.payload.terminal
            ? normalizeTerminalInfoFields(raw.payload.terminal)
            : raw.payload.terminal,
        },
      };
  }
}

type ConfigOutboundRaw = Extract<
  RawSessionOutboundMessage,
  {
    type:
      | "status"
      | "daemon.config.get.response"
      | "daemon.config.set.response"
      | "project.config.read.response"
      | "project.config.write.response";
  }
>;
const CONFIG_OUTBOUND_TYPES = new Set<RawSessionOutboundMessage["type"]>([
  "status",
  "daemon.config.get.response",
  "daemon.config.set.response",
  "project.config.read.response",
  "project.config.write.response",
]);
function normalizeConfigOutboundMessage(raw: ConfigOutboundRaw): SessionOutboundMessage {
  switch (raw.type) {
    case "status":
      return { ...raw, payload: normalizeStatusPayload(raw.payload) };
    case "daemon.config.get.response":
    case "daemon.config.set.response":
      return {
        ...raw,
        payload: {
          ...raw.payload,
          config: normalizeMutableDaemonConfig(raw.payload.config),
        },
      };
    case "project.config.read.response": {
      if (raw.payload.ok === false) return raw as SessionOutboundMessage;
      const { config, ...payload } = raw.payload;
      return {
        ...raw,
        payload: {
          ...payload,
          config: config === null ? null : normalizeBySpaceConfigRaw(config),
        },
      };
    }
    case "project.config.write.response": {
      if (raw.payload.ok === false) return raw as SessionOutboundMessage;
      const { config, ...payload } = raw.payload;
      return {
        ...raw,
        payload: {
          ...payload,
          config: normalizeBySpaceConfigRaw(config),
        },
      };
    }
  }
}

export function normalizeSessionOutboundMessage(
  raw: RawSessionOutboundMessage,
): SessionOutboundMessage {
  if (AGENT_OUTBOUND_TYPES.has(raw.type))
    return normalizeAgentOutboundMessage(raw as AgentOutboundRaw);
  if (WORKSPACE_OUTBOUND_TYPES.has(raw.type)) {
    return normalizeWorkspaceOutboundMessage(raw as WorkspaceOutboundRaw);
  }
  if (CHECKOUT_OUTBOUND_TYPES.has(raw.type)) {
    return normalizeCheckoutOutboundMessage(raw as CheckoutOutboundRaw);
  }
  if (TERMINAL_OUTBOUND_TYPES.has(raw.type)) {
    return normalizeTerminalOutboundMessage(raw as TerminalOutboundRaw);
  }
  if (CONFIG_OUTBOUND_TYPES.has(raw.type))
    return normalizeConfigOutboundMessage(raw as ConfigOutboundRaw);
  return raw as SessionOutboundMessage;
}

export function normalizeWSOutboundMessage(raw: RawSessionWebSocketMessage): WSOutboundMessage {
  if (raw.type === "session") {
    return {
      ...raw,
      message: normalizeSessionOutboundMessage(raw.message),
    };
  }
  return raw;
}

/**
 * Wrap session message in WebSocket envelope
 */
export function wrapSessionMessage(sessionMsg: SessionOutboundMessage): WSOutboundMessage {
  return {
    type: "session",
    message: sessionMsg,
  };
}
