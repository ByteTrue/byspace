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
  AgentHandoffResolveResponseMessageSchema,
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
  AgentTimelineListPromptsResponseMessageSchema,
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
  GetMessageDeliveryRequestSchema,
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
  UpdateAgentRequestMessageSchema,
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
  CheckoutCommitFileSchema,
  CheckoutCommitRequestSchema,
  CheckoutCommitResponseSchema,
  CheckoutCommitSchema,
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
  CheckoutPipelineJobSchema,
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
  StashEntrySchema,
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
  ParsedDiffFileSchema,
  ProjectIconGetRequestSchema,
  ProjectIconGetResponseSchema,
  ProjectIconSchema,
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
  ArchiveWorkspaceResponseMessageSchema,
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
  ProjectListRequestMessageSchema,
  ProjectListResponseMessageSchema,
  ProjectRemoveRequestSchema,
  ProjectRemoveResponsePayloadSchema,
  ProjectRemoveResponseSchema,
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
  WorkspacePinSetRequestSchema,
  WorkspacePinSetResponsePayloadSchema,
  WorkspacePinSetResponseSchema,
  WorkspaceProjectDescriptorPayloadSchema,
  WorkspaceRecoveryInspectRequestSchema,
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
  WorkspaceStateBucketSchema,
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
  AgentHandoffResolveResponseMessageSchema,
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
  AgentTimelineListPromptsResponseMessageSchema,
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
  GetMessageDeliveryRequestSchema,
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
  UpdateAgentRequestMessageSchema,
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
  ArchiveWorkspaceResponseMessageSchema,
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
  ProjectListRequestMessageSchema,
  ProjectListResponseMessageSchema,
  ProjectRemoveRequestSchema,
  ProjectRemoveResponsePayloadSchema,
  ProjectRemoveResponseSchema,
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
  WorkspacePinSetRequestSchema,
  WorkspacePinSetResponsePayloadSchema,
  WorkspacePinSetResponseSchema,
  WorkspaceProjectDescriptorPayloadSchema,
  WorkspaceRecoveryInspectRequestSchema,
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
  ProjectListRequestMessageSchema,
  FetchAgentRequestMessageSchema,
  DeleteAgentRequestMessageSchema,
  ArchiveAgentRequestMessageSchema,
  CloseItemsRequestMessageSchema,
  UpdateAgentRequestMessageSchema,
  ProjectRenameRequestSchema,
  ProjectIconSetRequestSchema,
  ProjectRemoveRequestSchema,
  WorkspacePinSetRequestSchema,
  WorkspaceLabelListRequestSchema,
  WorkspaceLabelAssignmentSetRequestSchema,
  WorkspaceLabelUpdateRequestSchema,
  WorkspaceLabelDeleteRequestSchema,
  WorkspaceLabelDeleteInspectRequestSchema,
  WorkspaceRecoveryInspectRequestSchema,
  WorkspaceRecoveryRestoreRequestSchema,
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
  WorkspaceArchiveUndoResponseMessageSchema,
  FetchAgentResponseMessageSchema,
  FetchAgentTimelineResponseMessageSchema,
  AgentTimelineReplacementMessageSchema,
  AgentTimelineListPromptsResponseMessageSchema,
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
  AgentDetachResponseMessageSchema,
  AgentRewindResponseMessageSchema,
  UpdateAgentResponseMessageSchema,
  ProjectRenameResponseSchema,
  ProjectIconSetResponseSchema,
  ProjectRemoveResponseSchema,
  WorkspacePinSetResponseSchema,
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
export type StatusMessage = z.infer<typeof StatusMessageSchema>;

export type RpcErrorMessage = z.infer<typeof RpcErrorMessageSchema>;

export type AgentUpdateMessage = Extract<SessionOutboundMessage, { type: "agent_update" }>;

export type WorkspaceSetupProgressMessage = z.infer<typeof WorkspaceSetupProgressMessageSchema>;

export type WorkspaceSetupSnapshot = z.infer<typeof WorkspaceSetupSnapshotSchema>;

export type WorkspaceSetupStatusResponseMessage = z.infer<
  typeof WorkspaceSetupStatusResponseMessageSchema
>;

export type WorkspaceSetupRunResponseMessage = z.infer<
  typeof WorkspaceSetupRunResponseMessageSchema
>;

export type AgentStreamMessage = z.infer<typeof AgentStreamMessageSchema>;

export type WorkspaceStateBucket = z.infer<typeof WorkspaceStateBucketSchema>;

export type WorkspaceDescriptorPayload = NormalizedWorkspaceDescriptorPayload;

export type WorkspaceProjectDescriptorPayload = z.infer<
  typeof WorkspaceProjectDescriptorPayloadSchema
>;

export type ProjectListResponseMessage = z.infer<typeof ProjectListResponseMessageSchema>;

export type WorkspaceScriptLifecycle = z.infer<typeof WorkspaceScriptLifecycleSchema>;

export type WorkspaceScriptHealth = z.infer<typeof WorkspaceScriptHealthSchema>;

export type WorkspaceScriptPayload = z.infer<typeof WorkspaceScriptPayloadSchema>;

export type FetchAgentsResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.list.response" }
>;

export type FetchAgentHistoryResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.history.list.response" }
>;

export type FetchRecentProviderSessionsResponseMessage = z.infer<
  typeof FetchRecentProviderSessionsResponseMessageSchema
>;

export type FetchWorkspacesResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "workspace.list.response" }
>;

export type ProjectAddResponse = z.infer<typeof ProjectAddResponseSchema>;

export type ProjectCreateDirectoryResponse = z.infer<typeof ProjectCreateDirectoryResponseSchema>;

export type ScriptStatusUpdateMessage = z.infer<typeof ScriptStatusUpdateMessageSchema>;

export type OpenProjectResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "project.open.response" }
>;

export type WorkspaceGithubSearchRepositoriesResponse = z.infer<
  typeof WorkspaceGithubSearchRepositoriesResponseSchema
>;

export type GithubRepository = z.infer<typeof GithubRepositorySchema>;

export type ProjectGithubCloneResponse = z.infer<typeof ProjectGithubCloneResponseSchema>;

export type WorkspaceScriptListRequest = z.infer<typeof WorkspaceScriptListRequestSchema>;

export type WorkspaceScriptStartRequest = z.infer<typeof WorkspaceScriptStartRequestSchema>;

export type WorkspaceScriptStopRequest = z.infer<typeof WorkspaceScriptStopRequestSchema>;

export type WorkspaceScriptTunnelOpenRequest = z.infer<
  typeof WorkspaceScriptTunnelOpenRequestSchema
>;

export type WorkspaceScriptTunnelCloseRequest = z.infer<
  typeof WorkspaceScriptTunnelCloseRequestSchema
>;

export type WorkspaceScriptListResponseMessage = z.infer<
  typeof WorkspaceScriptListResponseMessageSchema
>;

export type WorkspaceScriptStartResponseMessage = z.infer<
  typeof WorkspaceScriptStartResponseMessageSchema
>;

export type WorkspaceScriptStopResponseMessage = z.infer<
  typeof WorkspaceScriptStopResponseMessageSchema
>;

export type ArchiveWorkspaceResponseMessage = z.infer<typeof ArchiveWorkspaceResponseMessageSchema>;

export type FetchAgentResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.get.response" }
>;

export type FetchAgentTimelineResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.timeline.get.response" }
>;

export type AgentTimelineListPromptsResponseMessage = z.infer<
  typeof AgentTimelineListPromptsResponseMessageSchema
>;

export type AgentForkContextResponseMessage = z.infer<typeof AgentForkContextResponseMessageSchema>;

export type CancelAgentResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.cancel.response" }
>;

export type SendAgentMessageResponseMessage = z.infer<typeof SendAgentMessageResponseMessageSchema>;

export type SetAgentModeResponseMessage = z.infer<typeof SetAgentModeResponseMessageSchema>;

export type SetAgentModelResponseMessage = z.infer<typeof SetAgentModelResponseMessageSchema>;

export type SetAgentThinkingResponseMessage = z.infer<typeof SetAgentThinkingResponseMessageSchema>;

export type SetAgentFeatureResponseMessage = z.infer<typeof SetAgentFeatureResponseMessageSchema>;

export type AgentConfigApplyResponseMessage = z.infer<typeof AgentConfigApplyResponseMessageSchema>;

export type AgentHandoffResolveResponseMessage = z.infer<
  typeof AgentHandoffResolveResponseMessageSchema
>;

export type AgentDetachResponseMessage = z.infer<typeof AgentDetachResponseMessageSchema>;

export type AgentRewindResponseMessage = z.infer<typeof AgentRewindResponseMessageSchema>;

export type UpdateAgentResponseMessage = z.infer<typeof UpdateAgentResponseMessageSchema>;

export type ProjectRenameResponse = z.infer<typeof ProjectRenameResponseSchema>;

export type ProjectIconSetResponse = z.infer<typeof ProjectIconSetResponseSchema>;

export type ProjectRemoveResponse = Extract<
  SessionOutboundMessage,
  { type: "project.remove.response" }
>;

export type WorkspacePinSetResponse = z.infer<typeof WorkspacePinSetResponseSchema>;

export type WorkspacePinSetResponsePayload = z.infer<typeof WorkspacePinSetResponsePayloadSchema>;

export type WorkspaceRecoveryState = z.infer<typeof WorkspaceRecoveryStateSchema>;

export type WorkspaceRecoveryInspectResponse = z.infer<
  typeof WorkspaceRecoveryInspectResponseSchema
>;

export type WorkspaceRecoveryRestoreResponse = z.infer<
  typeof WorkspaceRecoveryRestoreResponseSchema
>;

export type WorkspaceCreateRequest = z.infer<typeof WorkspaceCreateRequestSchema>;

export type WorkspaceCreateResponse = z.infer<typeof WorkspaceCreateResponseSchema>;

export type ProjectRenameResponsePayload = z.infer<typeof ProjectRenameResponsePayloadSchema>;

export type ProjectRemoveResponsePayload = NormalizedProjectRemoveResponsePayload;

export type WaitForFinishResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.wait_for_finish.response" }
>;

export type AgentPermissionRequestMessage = z.infer<typeof AgentPermissionRequestMessageSchema>;

export type AgentPermissionResolvedMessage = z.infer<typeof AgentPermissionResolvedMessageSchema>;

export type AgentDeletedMessage = z.infer<typeof AgentDeletedMessageSchema>;

export type ListProviderModelsResponseMessage = z.infer<
  typeof ListProviderModelsResponseMessageSchema
>;

export type ListProviderModesResponseMessage = z.infer<
  typeof ListProviderModesResponseMessageSchema
>;

export type ListProviderFeaturesResponseMessage = z.infer<
  typeof ListProviderFeaturesResponseMessageSchema
>;

export type ListAvailableProvidersResponse = z.infer<typeof ListAvailableProvidersResponseSchema>;

export type DaemonGetStatusResponse = z.infer<typeof DaemonGetStatusResponseSchema>;

export type DaemonGetPairingOfferResponse = z.infer<typeof DaemonGetPairingOfferResponseSchema>;

export type DaemonAuthPasswordSetResponse = z.infer<typeof DaemonAuthPasswordSetResponseSchema>;

export type DaemonTailscaleSetRequest = z.infer<typeof DaemonTailscaleSetRequestSchema>;

export type DaemonClientsListResponse = z.infer<typeof DaemonClientsListResponseSchema>;

export type DaemonClientsChanged = z.infer<typeof DaemonClientsChangedSchema>;

export type DaemonConfigReloadResponse = z.infer<typeof DaemonConfigReloadResponseSchema>;

export type DiagnosticsResponse = z.infer<typeof DiagnosticsResponseSchema>;

export type GetProvidersSnapshotResponseMessage = z.infer<
  typeof GetProvidersSnapshotResponseMessageSchema
>;

export type ProvidersSnapshotUpdateMessage = z.infer<typeof ProvidersSnapshotUpdateMessageSchema>;

export type RefreshProvidersSnapshotResponseMessage = z.infer<
  typeof RefreshProvidersSnapshotResponseMessageSchema
>;

export type ProviderDiagnosticResponseMessage = z.infer<
  typeof ProviderDiagnosticResponseMessageSchema
>;

export type ScheduleCreateResponse = z.infer<typeof ScheduleCreateResponseSchema>;

export type ScheduleListResponse = z.infer<typeof ScheduleListResponseSchema>;

export type ScheduleInspectResponse = z.infer<typeof ScheduleInspectResponseSchema>;

export type ScheduleLogsResponse = z.infer<typeof ScheduleLogsResponseSchema>;

export type SchedulePauseResponse = z.infer<typeof SchedulePauseResponseSchema>;

export type ScheduleResumeResponse = z.infer<typeof ScheduleResumeResponseSchema>;

export type ScheduleDeleteResponse = z.infer<typeof ScheduleDeleteResponseSchema>;

export type ScheduleRunOnceResponse = z.infer<typeof ScheduleRunOnceResponseSchema>;

export type ScheduleUpdateResponse = z.infer<typeof ScheduleUpdateResponseSchema>;

// Type exports for inbound message types
export type FetchAgentsRequestMessage = z.infer<typeof FetchAgentsRequestMessageSchema>;

export type FetchAgentHistoryRequestMessage = z.infer<typeof FetchAgentHistoryRequestMessageSchema>;

export type FetchRecentProviderSessionsRequestMessage = z.infer<
  typeof FetchRecentProviderSessionsRequestMessageSchema
>;

export type FetchWorkspacesRequestMessage = z.infer<typeof FetchWorkspacesRequestMessageSchema>;

export type ProjectListRequestMessage = z.infer<typeof ProjectListRequestMessageSchema>;

export type FetchAgentRequestMessage = z.infer<typeof FetchAgentRequestMessageSchema>;

export type AgentForkContextRequestMessage = z.infer<typeof AgentForkContextRequestMessageSchema>;

export type SendAgentMessageRequest = z.infer<typeof SendAgentMessageRequestSchema>;

export type WaitForFinishRequest = z.infer<typeof WaitForFinishRequestSchema>;

export type CreateAgentRequestMessage = z.infer<typeof CreateAgentRequestMessageSchema>;

export type FirstAgentContext = z.infer<typeof FirstAgentContextSchema>;

export type ListProviderModelsRequestMessage = z.infer<
  typeof ListProviderModelsRequestMessageSchema
>;

export type ListProviderModesRequestMessage = z.infer<typeof ListProviderModesRequestMessageSchema>;

export type ListProviderFeaturesRequestMessage = z.infer<
  typeof ListProviderFeaturesRequestMessageSchema
>;

export type ListAvailableProvidersRequestMessage = z.infer<
  typeof ListAvailableProvidersRequestMessageSchema
>;

export type GetProvidersSnapshotRequestMessage = z.infer<
  typeof GetProvidersSnapshotRequestMessageSchema
>;

export type RefreshProvidersSnapshotRequestMessage = z.infer<
  typeof RefreshProvidersSnapshotRequestMessageSchema
>;

export type ProviderUsageListRequestMessage = z.infer<typeof ProviderUsageListRequestMessageSchema>;

export type ProviderDiagnosticRequestMessage = z.infer<
  typeof ProviderDiagnosticRequestMessageSchema
>;

export type ScheduleCreateRequest = z.infer<typeof ScheduleCreateRequestSchema>;

export type ScheduleListRequest = z.infer<typeof ScheduleListRequestSchema>;

export type ScheduleInspectRequest = z.infer<typeof ScheduleInspectRequestSchema>;

export type ScheduleLogsRequest = z.infer<typeof ScheduleLogsRequestSchema>;

export type SchedulePauseRequest = z.infer<typeof SchedulePauseRequestSchema>;

export type ScheduleResumeRequest = z.infer<typeof ScheduleResumeRequestSchema>;

export type ScheduleDeleteRequest = z.infer<typeof ScheduleDeleteRequestSchema>;

export type ScheduleRunOnceRequest = z.infer<typeof ScheduleRunOnceRequestSchema>;

export type ScheduleUpdateRequest = z.infer<typeof ScheduleUpdateRequestSchema>;

export type ResumeAgentRequestMessage = z.infer<typeof ResumeAgentRequestMessageSchema>;

export type DeleteAgentRequestMessage = z.infer<typeof DeleteAgentRequestMessageSchema>;

export type UpdateAgentRequestMessage = z.infer<typeof UpdateAgentRequestMessageSchema>;

export type ProjectIconSource = z.infer<typeof ProjectIconSourceSchema>;

export type ProjectRenameRequest = z.infer<typeof ProjectRenameRequestSchema>;

export type ProjectIconSetRequest = z.infer<typeof ProjectIconSetRequestSchema>;

export type ProjectRemoveRequest = z.infer<typeof ProjectRemoveRequestSchema>;

export type WorkspacePinSetRequest = z.infer<typeof WorkspacePinSetRequestSchema>;

export type WorkspaceRecoveryInspectRequest = z.infer<typeof WorkspaceRecoveryInspectRequestSchema>;

export type WorkspaceRecoveryRestoreRequest = z.infer<typeof WorkspaceRecoveryRestoreRequestSchema>;

export type SetAgentModeRequestMessage = z.infer<typeof SetAgentModeRequestMessageSchema>;

export type SetAgentModelRequestMessage = z.infer<typeof SetAgentModelRequestMessageSchema>;

export type SetAgentThinkingRequestMessage = z.infer<typeof SetAgentThinkingRequestMessageSchema>;

export type SetAgentFeatureRequestMessage = z.infer<typeof SetAgentFeatureRequestMessageSchema>;

export type AgentConfigApplyRequestMessage = z.infer<typeof AgentConfigApplyRequestMessageSchema>;

export type AgentHandoffResolveRequestMessage = z.infer<
  typeof AgentHandoffResolveRequestMessageSchema
>;

export type AgentDetachRequestMessage = z.infer<typeof AgentDetachRequestMessageSchema>;

export type AgentPermissionResponseMessage = z.infer<typeof AgentPermissionResponseMessageSchema>;

export type CheckoutStatusRequest = z.infer<typeof CheckoutStatusRequestSchema>;

export type CheckoutStatusResponse = z.infer<typeof CheckoutStatusResponseSchema>;

export type CheckoutStatusUpdate = NormalizedCheckoutStatusUpdate;

export type SubscribeCheckoutDiffRequest = z.infer<typeof SubscribeCheckoutDiffRequestSchema>;

export type UnsubscribeCheckoutDiffRequest = z.infer<typeof UnsubscribeCheckoutDiffRequestSchema>;

export type SubscribeCheckoutDiffResponse = z.infer<typeof SubscribeCheckoutDiffResponseSchema>;

export type CheckoutDiffUpdate = z.infer<typeof CheckoutDiffUpdateSchema>;

export type CheckoutCommitRequest = z.infer<typeof CheckoutCommitRequestSchema>;

export type CheckoutCommitResponse = z.infer<typeof CheckoutCommitResponseSchema>;

export type CheckoutMergeRequest = z.infer<typeof CheckoutMergeRequestSchema>;

export type CheckoutMergeResponse = z.infer<typeof CheckoutMergeResponseSchema>;

export type CheckoutMergeFromBaseRequest = z.infer<typeof CheckoutMergeFromBaseRequestSchema>;

export type CheckoutMergeFromBaseResponse = z.infer<typeof CheckoutMergeFromBaseResponseSchema>;

export type CheckoutPullRequest = z.infer<typeof CheckoutPullRequestSchema>;

export type CheckoutPullResponse = z.infer<typeof CheckoutPullResponseSchema>;

export type CheckoutPushRequest = z.infer<typeof CheckoutPushRequestSchema>;

export type CheckoutPushResponse = z.infer<typeof CheckoutPushResponseSchema>;

export type CheckoutRefreshRequest = z.infer<typeof CheckoutRefreshRequestSchema>;

export type CheckoutRefreshResponse = z.infer<typeof CheckoutRefreshResponseSchema>;

export type CheckoutDiscardChangesRequest = z.infer<typeof CheckoutDiscardChangesRequestSchema>;

export type CheckoutDiscardChangesResponse = z.infer<typeof CheckoutDiscardChangesResponseSchema>;

export type CheckoutCommitFile = z.infer<typeof CheckoutCommitFileSchema>;

export type CheckoutCommit = z.infer<typeof CheckoutCommitSchema>;

export type CheckoutCommitsListRequest = z.infer<typeof CheckoutCommitsListRequestSchema>;

export type CheckoutCommitsListResponse = z.infer<typeof CheckoutCommitsListResponseSchema>;

export type CheckoutWorktree = z.infer<typeof CheckoutWorktreeSchema>;

export type CheckoutWorktreesListRequest = z.infer<typeof CheckoutWorktreesListRequestSchema>;

export type CheckoutWorktreesListResponse = z.infer<typeof CheckoutWorktreesListResponseSchema>;

export type CheckoutCommitFileDiffRequest = z.infer<typeof CheckoutCommitFileDiffRequestSchema>;

export type CheckoutCommitFileDiffResponse = z.infer<typeof CheckoutCommitFileDiffResponseSchema>;

export type ParsedDiffFile = z.infer<typeof ParsedDiffFileSchema>;

export type CheckoutPrCreateRequest = z.infer<typeof CheckoutPrCreateRequestSchema>;

export type CheckoutPrCreateResponse = z.infer<typeof CheckoutPrCreateResponseSchema>;

export type CheckoutPrMergeRequest = z.infer<typeof CheckoutPrMergeRequestSchema>;

export type CheckoutPrMergeResponse = z.infer<typeof CheckoutPrMergeResponseSchema>;

export type CheckoutPrMergeMethod = z.infer<typeof CheckoutPrMergeRequestSchema>["mergeMethod"];

export type CheckoutForgeSetAutoMergeRequest = z.infer<
  typeof CheckoutForgeSetAutoMergeRequestSchema
>;

export type CheckoutForgeSetAutoMergeResponse = z.infer<
  typeof CheckoutForgeSetAutoMergeResponseSchema
>;

export type CheckoutForgeGetCheckDetailsRequest = z.infer<
  typeof CheckoutForgeGetCheckDetailsRequestSchema
>;

export type CheckoutCheckDetails = NormalizedCheckoutCheckDetails;

export type CheckoutGithubCheckDetails = NormalizedCheckoutCheckDetails;

export type CheckoutPipeline = NormalizedCheckoutPipeline;

export type CheckoutPipelineStage = NormalizedCheckoutPipelineStage;

export type CheckoutPipelineJob = z.infer<typeof CheckoutPipelineJobSchema>;

export type CheckoutForgeGetCheckDetailsResponse = Extract<
  SessionOutboundMessage,
  { type: "checkout.forge.get_check_details.response" }
>;

export type PullRequestMergeable = NormalizedCheckoutPrStatus["mergeable"];

export type CheckoutPrStatusRequest = z.infer<typeof CheckoutPrStatusRequestSchema>;

export type CheckoutPrStatusResponse = Extract<
  SessionOutboundMessage,
  { type: "checkout.pr.get_status.response" }
>;

export type PullRequestTimelineRequest = z.infer<typeof PullRequestTimelineRequestSchema>;

export type PullRequestTimelineItem = NormalizedPullRequestTimelineItem;

export type PullRequestTimelineResponse = NormalizedPullRequestTimelineResponse;

export type CheckoutSwitchBranchRequest = z.infer<typeof CheckoutSwitchBranchRequestSchema>;

export type CheckoutSwitchBranchResponse = z.infer<typeof CheckoutSwitchBranchResponseSchema>;

export type CheckoutRenameBranchRequest = z.infer<typeof CheckoutRenameBranchRequestSchema>;

export type CheckoutRenameBranchResponse = z.infer<typeof CheckoutRenameBranchResponseSchema>;

export type StashSaveRequest = z.infer<typeof StashSaveRequestSchema>;

export type StashSaveResponse = z.infer<typeof StashSaveResponseSchema>;

export type StashPopRequest = z.infer<typeof StashPopRequestSchema>;

export type StashPopResponse = z.infer<typeof StashPopResponseSchema>;

export type StashListRequest = z.infer<typeof StashListRequestSchema>;

export type StashListResponse = z.infer<typeof StashListResponseSchema>;

export type StashEntry = z.infer<typeof StashEntrySchema>;

export type ValidateBranchRequest = z.infer<typeof ValidateBranchRequestSchema>;

export type ValidateBranchResponse = z.infer<typeof ValidateBranchResponseSchema>;

export type BranchSuggestionsRequest = z.infer<typeof BranchSuggestionsRequestSchema>;

export type BranchSuggestionsResponse = z.infer<typeof BranchSuggestionsResponseSchema>;

export type ForgeSearchItem = z.infer<typeof ForgeSearchItemSchema>;

export type ForgeSearchKind = "issue" | "change_request";

export type ForgeSearchRequest = z.infer<typeof ForgeSearchRequestSchema>;

export type ForgeSearchResponse = z.infer<typeof ForgeSearchResponseSchema>;

export type ChangeRequestCheckoutSource = z.infer<typeof ChangeRequestCheckoutSourceSchema>;

export type CreateBySpaceWorktreeRequest =
  import("./generated/domains/workspace-messages.gen.js").CreateBySpaceWorktreeRequest;

export type DirectorySuggestionsRequest = z.infer<typeof DirectorySuggestionsRequestSchema>;

export type DirectorySuggestionsResponse = Extract<
  SessionOutboundMessage,
  { type: "project.directory.suggest.response" }
>;

export type BySpaceWorktreeListRequest = z.infer<typeof BySpaceWorktreeListRequestSchema>;

export type BySpaceWorktreeListResponse = z.infer<typeof BySpaceWorktreeListResponseSchema>;

export type BySpaceWorktreeArchiveRequest = z.infer<typeof BySpaceWorktreeArchiveRequestSchema>;

export type BySpaceWorktreeArchiveResponse = z.infer<typeof BySpaceWorktreeArchiveResponseSchema>;

export type WorkspaceSetupStatusRequest = z.infer<typeof WorkspaceSetupStatusRequestSchema>;

export type WorkspaceSetupRunRequest = z.infer<typeof WorkspaceSetupRunRequestSchema>;

export type OpenProjectRequest = z.infer<typeof OpenProjectRequestSchema>;

export type ProjectAddRequest = z.infer<typeof ProjectAddRequestSchema>;

export type ProjectCreateDirectoryRequest = z.infer<typeof ProjectCreateDirectoryRequestSchema>;

export type ProjectCreateDirectoryErrorCode = z.infer<typeof ProjectCreateDirectoryErrorCodeSchema>;

export type WorkspaceGithubSearchRepositoriesRequest = z.infer<
  typeof WorkspaceGithubSearchRepositoriesRequestSchema
>;

export type ProjectGithubCloneRequest = z.infer<typeof ProjectGithubCloneRequestSchema>;

export type ProjectGithubCloneProtocol = z.infer<typeof ProjectGithubCloneProtocolSchema>;

export type ArchiveWorkspaceRequest = z.infer<typeof ArchiveWorkspaceRequestSchema>;

export type WorkspaceClearAttentionRequest = z.infer<typeof WorkspaceClearAttentionRequestSchema>;

export type WorkspaceMarkUnreadRequest = z.infer<typeof WorkspaceMarkUnreadRequestSchema>;

export type FileExplorerRequest = z.infer<typeof FileExplorerRequestSchema>;

export type FileExplorerResponse = z.infer<typeof FileExplorerResponseSchema>;

export type FileVersion = z.infer<typeof FileVersionSchema>;

export type FileSubscribeRequest = z.infer<typeof FileSubscribeRequestSchema>;

export type FileSubscribeResponse = z.infer<typeof FileSubscribeResponseSchema>;

export type FileUnsubscribeRequest = z.infer<typeof FileUnsubscribeRequestSchema>;

export type FileUnsubscribeResponse = z.infer<typeof FileUnsubscribeResponseSchema>;

export type FileWriteRequest = z.infer<typeof FileWriteRequestSchema>;

export type FileWriteResponse = z.infer<typeof FileWriteResponseSchema>;

export type FileEntryCreateRequest = z.infer<typeof FileEntryCreateRequestSchema>;

export type FileEntryCreateResponse = z.infer<typeof FileEntryCreateResponseSchema>;

export type FileEntryRenameRequest = z.infer<typeof FileEntryRenameRequestSchema>;

export type FileEntryRenameResponse = z.infer<typeof FileEntryRenameResponseSchema>;

export type FileEntryDuplicateRequest = z.infer<typeof FileEntryDuplicateRequestSchema>;

export type FileEntryDuplicateResponse = z.infer<typeof FileEntryDuplicateResponseSchema>;

export type FileEntryDeleteRequest = z.infer<typeof FileEntryDeleteRequestSchema>;

export type FileEntryDeleteResponse = z.infer<typeof FileEntryDeleteResponseSchema>;

export type FileWriteResult = z.infer<typeof FileWriteResultSchema>;

export type FileUpdate = z.infer<typeof FileUpdateSchema>;

export type ProjectIconGetRequest = z.infer<typeof ProjectIconGetRequestSchema>;

export type ProjectIconGetResponse = z.infer<typeof ProjectIconGetResponseSchema>;

export type ProjectIcon = z.infer<typeof ProjectIconSchema>;

export type FileDownloadTokenRequest = z.infer<typeof FileDownloadTokenRequestSchema>;

export type FileDownloadTokenResponse = z.infer<typeof FileDownloadTokenResponseSchema>;

export type FileUploadRequest = z.infer<typeof FileUploadRequestSchema>;

export type FileUploadResponse = z.infer<typeof FileUploadResponseSchema>;

export type RestartServerRequestMessage = z.infer<typeof RestartServerRequestMessageSchema>;

export type ShutdownServerRequestMessage = z.infer<typeof ShutdownServerRequestMessageSchema>;

export type ClearAgentAttentionMessage = z.infer<typeof ClearAgentAttentionMessageSchema>;

export type ClearAgentAttentionResponseMessage = Extract<
  SessionOutboundMessage,
  { type: "agent.clear_attention.response" }
>;

export type ConnectionHeartbeatMessage = z.infer<typeof ConnectionHeartbeatMessageSchema>;

export type ListCommandsRequest = z.infer<typeof ListCommandsRequestSchema>;

export type ListCommandsResponse = z.infer<typeof ListCommandsResponseSchema>;

export type RegisterPushTokenMessage = z.infer<typeof RegisterPushTokenMessageSchema>;

export type PushUnregisterRequest = z.infer<typeof PushUnregisterRequestSchema>;

export type PushUnregisterResponse = z.infer<typeof PushUnregisterResponseSchema>;

export type ChiefGetStatusRequest = z.infer<typeof ChiefGetStatusRequestSchema>;

export type ChiefGetStatusResponse = z.infer<typeof ChiefGetStatusResponseSchema>;

export type ChiefTriggerRequest = z.infer<typeof ChiefTriggerRequestSchema>;

export type ChiefTriggerResponse = z.infer<typeof ChiefTriggerResponseSchema>;

export type ChiefInventoryListRequest = z.infer<typeof ChiefInventoryListRequestSchema>;

export type ChiefInventoryListResponse = z.infer<typeof ChiefInventoryListResponseSchema>;

export type ChiefInboxAckRequest = z.infer<typeof ChiefInboxAckRequestSchema>;

export type ChiefInboxAckResponse = z.infer<typeof ChiefInboxAckResponseSchema>;

export type ChiefInboxListRequest = z.infer<typeof ChiefInboxListRequestSchema>;

export type ChiefSessionListRequest = z.infer<typeof ChiefSessionListRequestSchema>;

export type ChiefInboxListResponse = z.infer<typeof ChiefInboxListResponseSchema>;

export type ChiefSessionListResponse = z.infer<typeof ChiefSessionListResponseSchema>;

export type ChiefSessionManageRequest = z.infer<typeof ChiefSessionManageRequestSchema>;

export type ChiefSessionManageResponse = z.infer<typeof ChiefSessionManageResponseSchema>;

export type ChiefStatusUpdateMessage = z.infer<typeof ChiefStatusUpdateMessageSchema>;

// Terminal message types
export type ListTerminalsRequest = z.infer<typeof ListTerminalsRequestSchema>;

export type ListTerminalsResponse = Extract<
  SessionOutboundMessage,
  { type: "terminal.list.response" }
>;

export type SubscribeTerminalsRequest = z.infer<typeof SubscribeTerminalsRequestSchema>;

export type UnsubscribeTerminalsRequest = z.infer<typeof UnsubscribeTerminalsRequestSchema>;

export type TerminalsChanged = Extract<SessionOutboundMessage, { type: "terminals_changed" }>;

export type CreateTerminalRequest = z.infer<typeof CreateTerminalRequestSchema>;

export type CreateTerminalResponse = Extract<
  SessionOutboundMessage,
  { type: "terminal.create.response" }
>;

export type RenameTerminalRequest = z.infer<typeof RenameTerminalRequestSchema>;

export type RenameTerminalResponse = z.infer<typeof RenameTerminalResponseSchema>;

export type TerminalShellDetectRequest = z.infer<typeof TerminalShellDetectRequestSchema>;

export type TerminalShellDetectResponse = z.infer<typeof TerminalShellDetectResponseSchema>;

export type SubscribeTerminalRequest = z.infer<typeof SubscribeTerminalRequestSchema>;

export type SubscribeTerminalResponse = z.infer<typeof SubscribeTerminalResponseSchema>;

export type UnsubscribeTerminalRequest = z.infer<typeof UnsubscribeTerminalRequestSchema>;

export type TerminalInput = z.infer<typeof TerminalInputSchema>;

export type TerminalCell = z.infer<typeof TerminalCellSchema>;

export type TerminalCursorStyle = z.infer<typeof TerminalCursorStyleSchema>;

export type TerminalCursor = z.infer<typeof TerminalCursorSchema>;

export type TerminalState = z.infer<typeof TerminalStateSchema>;

export type CloseItemsRequest = z.infer<typeof CloseItemsRequestMessageSchema>;

export type CloseItemsResponse = z.infer<typeof CloseItemsResponseSchema>;

export type KillTerminalRequest = z.infer<typeof KillTerminalRequestSchema>;

export type KillTerminalResponse = z.infer<typeof KillTerminalResponseSchema>;

export type CaptureTerminalRequest = z.infer<typeof CaptureTerminalRequestSchema>;

export type CaptureTerminalResponse = z.infer<typeof CaptureTerminalResponseSchema>;

export type TerminalStreamExit = z.infer<typeof TerminalStreamExitSchema>;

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

export const WSTunnelHandshakeResponseSchema = z.discriminatedUnion("type", [
  WSTunnelReadyMessageSchema,
  WSTunnelErrorMessageSchema,
]);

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
 * Extract session message from WebSocket message
 * Returns null if message should be handled at WS level only
 */
export function extractSessionMessage(wsMsg: WSInboundMessage): SessionInboundMessage | null {
  if (wsMsg.type === "session") {
    return wsMsg.message;
  }
  // Ping is WS-level only.
  return null;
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
