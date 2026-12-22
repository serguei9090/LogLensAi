import { beforeEach, describe, expect, it, vi } from "vitest";

const callSidecarMock = vi.fn();
const toastErrorMock = vi.fn();
const toastSuccessMock = vi.fn();
const toastInfoMock = vi.fn();

const ingestionState = {
  setImportProcessing: vi.fn(),
  setImportOpen: vi.fn(),
  addTransitioningSource: vi.fn(),
  removeTransitioningSource: vi.fn(),
  addLiveSource: vi.fn(),
  startPolling: vi.fn(),
  startIngestion: vi.fn(),
  stopIngestion: vi.fn(),
};

const workspaceState = {
  createSource: vi.fn(),
  setActiveSource: vi.fn(),
};

const investigationState = {
  setLogs: vi.fn(),
  setTailing: vi.fn(),
};

vi.mock("@/lib/hooks/useSidecarBridge", () => ({
  callSidecar: (...args: unknown[]) => callSidecarMock(...args),
}));

vi.mock("sonner", () => ({
  toast: {
    error: (...args: unknown[]) => toastErrorMock(...args),
    success: (...args: unknown[]) => toastSuccessMock(...args),
    info: (...args: unknown[]) => toastInfoMock(...args),
  },
}));

vi.mock("@/store/ingestion", () => ({
  useIngestionStore: {
    getState: () => ingestionState,
  },
}));

vi.mock("@/store/workspaceStore", () => ({
  useWorkspaceStore: {
    getState: () => workspaceState,
  },
}));

vi.mock("@/store/investigationStore", () => ({
  useInvestigationStore: {
    getState: () => investigationState,
  },
}));

import { importSshStream } from "./remoteIngest";

describe("importSshStream", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    workspaceState.createSource.mockResolvedValue({ id: "src-ssh-1" });
  });

  it("surfaces host key verification errors and cleans up ingestion state", async () => {
    const errMsg =
      "SSH connection failed: SSH host key verification failed: unknown host key for 127.0.0.1:2222";
    callSidecarMock.mockRejectedValueOnce(new Error(errMsg));
    const setTailingSourceIds = vi.fn();

    await importSshStream(
      "ws-1",
      "127.0.0.1",
      2222,
      "alice",
      "secret",
      "/var/log/app.log",
      true,
      null,
      setTailingSourceIds,
    );

    expect(callSidecarMock).toHaveBeenCalledWith(
      expect.objectContaining({
        method: "start_ssh_tail",
        silent: true,
      }),
    );
    expect(toastErrorMock).toHaveBeenCalledWith("SSH host key verification failed", {
      description: errMsg,
    });
    expect(ingestionState.removeTransitioningSource).toHaveBeenCalledWith("src-ssh-1");
    expect(ingestionState.stopIngestion).toHaveBeenCalledWith("src-ssh-1");
    expect(ingestionState.setImportProcessing).toHaveBeenLastCalledWith(false);
    expect(setTailingSourceIds).not.toHaveBeenCalled();
    expect(investigationState.setTailing).not.toHaveBeenCalled();
  });

  it("forwards optional knownHostsPath and hostKey to start_ssh_tail", async () => {
    callSidecarMock.mockResolvedValueOnce({ status: "started", source_id: "src-ssh-1" });
    const setTailingSourceIds = vi.fn();

    await importSshStream(
      "ws-1",
      "127.0.0.1",
      2222,
      "alice",
      "secret",
      "/var/log/app.log",
      true,
      null,
      setTailingSourceIds,
      {
        knownHostsPath: "/tmp/known_hosts",
        hostKey: "SHA256:testfingerprint",
      },
    );

    expect(callSidecarMock).toHaveBeenCalledWith({
      method: "start_ssh_tail",
      params: {
        host: "127.0.0.1",
        port: 2222,
        username: "alice",
        password: "secret",
        filepath: "/var/log/app.log",
        workspace_id: "ws-1",
        folder_id: null,
        known_hosts_path: "/tmp/known_hosts",
        host_key: "SHA256:testfingerprint",
      },
      silent: true,
    });
    expect(toastSuccessMock).toHaveBeenCalled();
  });
});
