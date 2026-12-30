// 登录要提交的参数
export interface LoginPayload {
  userName: string;
  password: string;
}

// 一个登录账号在接口里的写法。管理员什么都能做、能看全部应用；普通用户只能做勾了的功能，只能看勾给它的应用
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

// 新建、修改账号时提交的内容。修改时没给的项不动
export interface UserInput {
  userName?: string;
  /** 新建时必填 */
  password?: string;
  role?: "admin" | "user";
  permissions?: string[];
  apps?: string[];
  enabled?: boolean;
}

// 登录、刷新成功后发回的一对令牌
export interface Tokens {
  access_token: string;
  refresh_token: string;
  token_type: string;
  expires_in: number;
  admin: AdminProfile;
}
