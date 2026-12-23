import type { DaemonHelloRejection } from "@/daemon/daemon-connection";

export interface HostRefusalSheetModelState {
  retainedRejection: DaemonHelloRejection | null;
  password: string;
  isPasswordVisible: boolean;
  isSubmitting: boolean;
  errorMessage: string | null;
  passwordChosenEpisode: number | null;
}

export type HostRefusalSheetModelAction =
  | { type: "rejection_synced"; rejection: DaemonHelloRejection }
  | { type: "password_changed"; value: string }
  | { type: "password_visibility_toggled" }
  | { type: "password_chosen"; episode: number }
  | { type: "password_rejected"; message: string }
  | { type: "submission_started" }
  | { type: "submission_finished" }
  | { type: "submission_error"; message: string | null };

export function openHostRefusalSheetModelState(
  rejection: DaemonHelloRejection | null,
): HostRefusalSheetModelState {
  return {
    retainedRejection: rejection,
    password: "",
    isPasswordVisible: false,
    isSubmitting: false,
    errorMessage: null,
    passwordChosenEpisode: null,
  };
}

export function hostRefusalSheetModelReducer(
  state: HostRefusalSheetModelState,
  action: HostRefusalSheetModelAction,
): HostRefusalSheetModelState {
  switch (action.type) {
    case "rejection_synced":
      return state.retainedRejection === action.rejection
        ? state
        : { ...state, retainedRejection: action.rejection };
    case "password_changed":
      return { ...state, password: action.value, errorMessage: null };
    case "password_visibility_toggled":
      return { ...state, isPasswordVisible: !state.isPasswordVisible };
    case "password_chosen":
      return { ...state, passwordChosenEpisode: action.episode };
    case "password_rejected":
      return { ...state, password: "", errorMessage: action.message };
    case "submission_started":
      return { ...state, isSubmitting: true, errorMessage: null };
    case "submission_finished":
      return { ...state, isSubmitting: false };
    case "submission_error":
      return { ...state, errorMessage: action.message };
  }
}
