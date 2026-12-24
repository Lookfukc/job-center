// 登录要提交的参数
export interface LoginPayload {
  userName: string;
  password: string;
}

// 管理员在接口里的写法
export interface AdminProfile {
  id: string;
  userName: string;
  createdAt: string | null;
}

// 登录、刷新成功后发回的一对令牌
export interface Tokens {
  access_token: string;
  refresh_token: string;
  token_type: string;
  expires_in: number;
  admin: AdminProfile;
}
