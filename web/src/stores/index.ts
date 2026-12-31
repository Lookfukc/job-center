import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import type { AdminProfile, Tokens } from "@/types/auth";

// 登录状态：一对令牌和当前用户。保存在 sessionStorage 中，关闭标签页后清除。
interface AuthState {
  access_token: string;
  refresh_token: string;
  token_type: string;
  /** 访问令牌的过期时间（秒） */
  expires_in: number;
  user: AdminProfile | null;

  setTokens: (tokens: Tokens) => void;
  setUser: (user: AdminProfile | null) => void;
  getToken: () => string;
  isAuthenticated: () => boolean;
  setLogout: () => void;
}

const empty = {
  access_token: "",
  refresh_token: "",
  token_type: "",
  expires_in: 0,
  user: null,
};

export const useAuthStore = create<AuthState>()(
  persist(
    (set, get) => ({
      ...empty,

      setTokens: (tokens) =>
        set({
          access_token: tokens.access_token,
          refresh_token: tokens.refresh_token,
          token_type: tokens.token_type,
          expires_in: tokens.expires_in,
          user: tokens.admin,
        }),
      setUser: (user) => set({ user }),
      getToken: () => get().access_token,
      isAuthenticated: () => !!get().access_token,
      setLogout: () => set({ ...empty }),
    }),
    {
      name: "job-center-auth",
      storage: createJSONStorage(() => sessionStorage),
    },
  ),
);
