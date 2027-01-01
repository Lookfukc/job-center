// 登录接口提交的参数
export interface LoginPayload {
  userName: string;
  password: string;
}

// 用户在接口中的表示。管理员拥有全部权限、可查看全部应用；普通用户仅可执行勾选的功能、仅可查看被授权的应用。
export interface AdminProfile {
  id: string;
  userName: string;
  role: "admin" | "user" | "";
  enabled: boolean;
  permissions: string[];
  apps: string[];
  createdAt: string | null;
  updatedAt: string | null;
}

// 新建、修改用户时提交的内容。修改时未指定的项保持不变。
export interface UserInput {
  userName?: string;
  /** 新建时必填 */
  password?: string;
  role?: "admin" | "user";
  permissions?: string[];
  apps?: string[];
  enabled?: boolean;
}

// 登录、刷新成功后返回的一对令牌
export interface Tokens {
  access_token: string;
  refresh_token: string;
  token_type: string;
  expires_in: number;
  admin: AdminProfile;
}
