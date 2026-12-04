import { reactive } from "vue";
import {
  ApiError,
  apiErrorMessage,
  apiRequest,
  type AuthPayload,
  type SetupRequest,
  type SetupResponse,
  type SetupStatus,
  type User,
} from "@/api/client";

export const authState = reactive({
  ready: false,
  bootError: "",
  initialized: false,
  setupRequired: true,
  version: "",
  dataRoot: "",
  user: null as User | null,
  csrfToken: "",
  busy: false,
});

let bootstrapPromise: Promise<void> | null = null;

/** Reads setup status and, when initialized, the current session (GET /auth/me). */
export async function bootstrapAuth(force = false): Promise<void> {
  if (authState.ready && !force) return;
  if (bootstrapPromise) return bootstrapPromise;

  bootstrapPromise = (async () => {
    authState.bootError = "";
    try {
      const status = await apiRequest<SetupStatus>("/setup/status");
      authState.initialized = status.initialized;
      authState.setupRequired = status.setupRequired;
      authState.version = status.version;
      authState.dataRoot = status.dataRoot || "";
      if (status.initialized) {
        const authenticated = await refreshSession();
        if (!authenticated) authState.user = null;
      } else {
        authState.user = null;
        authState.csrfToken = "";
      }
    } catch (error) {
      authState.bootError = apiErrorMessage(error);
      authState.initialized = false;
      authState.setupRequired = true;
    } finally {
      authState.ready = true;
      bootstrapPromise = null;
    }
  })();

  return bootstrapPromise;
}

/** GET /auth/me — authoritative user + csrfToken for the current cookie session. */
export async function refreshSession(): Promise<boolean> {
  try {
    const payload = await apiRequest<AuthPayload>("/auth/me");
    authState.user = payload.user;
    authState.csrfToken = payload.csrfToken;
    return true;
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) {
      authState.user = null;
      authState.csrfToken = "";
      return false;
    }
    throw error;
  }
}

export async function login(username: string, password: string): Promise<void> {
  authState.busy = true;
  try {
    const payload = await apiRequest<AuthPayload>("/auth/login", {
      method: "POST",
      body: { username, password },
    });
    authState.user = payload.user;
    authState.csrfToken = payload.csrfToken;
    // Login already returned a CSRF token; /auth/me confirms the cookie session is live.
    await refreshSession();
    authState.initialized = true;
    authState.setupRequired = false;
  } finally {
    authState.busy = false;
  }
}

export async function logout(): Promise<void> {
  try {
    await apiRequest<void>("/auth/logout", { method: "POST", csrfToken: authState.csrfToken });
  } finally {
    authState.user = null;
    authState.csrfToken = "";
  }
}

export async function completeSetup(payload: SetupRequest): Promise<SetupResponse> {
  authState.busy = true;
  try {
    const response = await apiRequest<SetupResponse>("/setup", { method: "POST", body: payload });
    authState.initialized = true;
    authState.setupRequired = false;
    authState.dataRoot = response.dataRoot;
    return response;
  } finally {
    authState.busy = false;
  }
}
