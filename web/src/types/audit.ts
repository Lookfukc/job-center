// 操作记录里的一条：谁、什么时候、从哪个地址、做了什么
export interface AuditLog {
  id: number;
  userName: string;
  /** 做了什么，比如「执行了任务」 */
  action: string;
  /** 对谁做的，比如「应用：demo，任务：cleanup」 */
  detail: string;
  ip: string;
  createdAt: string;
}
