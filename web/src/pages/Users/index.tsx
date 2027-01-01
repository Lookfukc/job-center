import { useEffect, useState } from "react";
import { App as AntdApp, Alert, Button, Form, Input, Modal, Popconfirm, Select, Switch, Table, Tag, Tooltip, TreeSelect } from "antd";
import type { TableColumnsType } from "antd";
import { PlusOutlined, ReloadOutlined } from "@ant-design/icons";
import { appsApi, usersApi } from "@/api";
import { errorMessage } from "@/api/request";
import { useFetch } from "@/hooks/useFetch";
import { useQueryState } from "@/hooks/useQueryState";
import { DEFAULT_PERMS, PERM_PAGES, perm, permTitle } from "@/perms";
import { useAuthStore } from "@/stores";
import { fmtTime } from "@/utils/format";
import { PAGE_SIZE, PAGE_SIZE_OPTIONS } from "@/utils/paging";
import type { AdminProfile, UserInput } from "@/types/auth";
import "./users.scss";

const ROLES = [
  { value: "admin", label: "管理员" },
  { value: "user", label: "普通用户" },
];

const isAdmin = (r: AdminProfile) => r.role === "admin" || r.role === "";

// 普通用户的功能选择：按菜单分组的树。菜单层只作分组，不带勾选框；勾选的是菜单下的功能。
const PERM_TREE = PERM_PAGES.map((p) => ({
  title: p.title,
  value: p.key,
  checkable: false,
  selectable: false,
  children: p.actions.map((a) => ({ title: a.title, value: perm(p.key, a.key), isLeaf: true })),
}));

// 勾选菜单下的某个功能时，同时勾选该菜单的「查看」：否则打开菜单后无法看到任何内容
function withViews(checked: string[] = []): string[] {
  const out = new Set(checked);
  checked.forEach((id) => {
    const i = id.indexOf(":");
    if (id.slice(i + 1) !== "view") out.add(id.slice(0, i) + ":view");
  });
  return [...out];
}

// 重置密码时生成 12 位随机密码：只显示一次，由管理员转交给该用户
function randomPassword() {
  const chars = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789";
  const buf = new Uint8Array(12);
  crypto.getRandomValues(buf);
  return Array.from(buf, (b) => chars[b % chars.length]).join("");
}

export default function Users() {
  const { message } = AntdApp.useApp();
  const myId = useAuthStore((s) => s.user?.id);
  const [params, patch] = useQueryState();
  const keyword = params.get("keyword") ?? "";
  const page = Number(params.get("page")) || 1;
  const pageSize = Number(params.get("pageSize")) || PAGE_SIZE;
  // 关键字在输入框中修改，按 Enter 键或点击搜索按钮后生效
  const [draft, setDraft] = useState(keyword);
  useEffect(() => setDraft(keyword), [keyword]);
  const list = useFetch(() => usersApi.list({ page, pageSize, keyword }), [page, pageSize, keyword]);
  const rows = list.data?.items ?? [];
  const total = list.data?.total ?? 0;
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<AdminProfile | "new" | null>(null);
  const [saving, setSaving] = useState(false);
  const [form] = Form.useForm<UserInput>();
  const role = Form.useWatch("role", form) ?? "user";
  // 是否正在编辑当前登录的用户：当前用户的密码不在此处修改，修改会使当前登录失效
  const editingSelf = !!editing && editing !== "new" && editing.id === myId;

  const apps = useAppNames();

  const search = () => patch({ keyword: draft.trim() || null, page: null });
  const resetFilter = () => {
    setDraft("");
    patch({ keyword: null, page: null });
  };
  // 保存、删除等操作之后刷新列表
  const reload = () => {
    setError("");
    list.refresh();
  };

  // 打开新建或修改用户的弹窗
  const open = (who: AdminProfile | "new") => {
    setEditing(who);
    form.resetFields();
    if (who === "new") form.setFieldsValue({ userName: "", password: "", role: "user", permissions: DEFAULT_PERMS, apps: [] });
    else form.setFieldsValue({ userName: who.userName, password: "", role: who.role || "admin", permissions: who.permissions ?? [], apps: who.apps ?? [] });
  };

  const save = async (v: UserInput) => {
    if (!editing) return;
    setSaving(true);
    try {
      const asAdmin = v.role === "admin";
      const payload: UserInput = asAdmin
        ? { role: "admin" }
        : { role: "user", permissions: withViews(v.permissions), apps: (v.apps ?? []).map((a) => a.trim()).filter(Boolean) };
      if (editing === "new") {
        await usersApi.create({ ...payload, userName: v.userName?.trim(), password: v.password });
        message.success("用户已创建");
      } else {
        // 修改时填写了密码则一并修改：该用户的所有登录失效，需重新登录
        const pwd = v.password?.trim() ?? "";
        await usersApi.update(editing.id, pwd ? { ...payload, password: pwd } : payload);
        message.success(pwd ? "已保存，密码已修改：该用户需重新登录" : "已保存");
      }
      setEditing(null);
      reload();
    } catch (err) {
      message.error(errorMessage(err, "保存失败"));
    } finally {
      setSaving(false);
    }
  };

  const run = async (what: string, fn: () => Promise<unknown>, done: string) => {
    try {
      await fn();
      message.success(done);
      reload();
    } catch (err) {
      message.error(errorMessage(err, `${what}失败`));
    }
  };

  const reset = (who: AdminProfile) => {
    const pwd = randomPassword();
    Modal.confirm({
      title: `重置「${who.userName}」的密码`,
      content: "重置后该用户的所有登录均失效，需重新登录。",
      okText: "重置",
      onOk: async () => {
        await usersApi.resetPassword(who.id, pwd);
        Modal.success({
          title: "密码已重置",
          content: (
            <div>
              <p>
                新密码：<code className="mono">{pwd}</code>
              </p>
              <p className="muted">仅显示一次，请立即转交给该用户。</p>
            </div>
          ),
        });
      },
    });
  };

  const columns: TableColumnsType<AdminProfile> = [
    {
      title: "用户名",
      dataIndex: "userName",
      width: 150,
      render: (v: string, r) => (
        <span className="cell-inline">
          <span className="cell-main">{v}</span>
          {r.id === myId && <Tag bordered={false}>当前用户</Tag>}
        </span>
      ),
    },
    { title: "角色", dataIndex: "role", width: 80, render: (_: unknown, r) => (isAdmin(r) ? "管理员" : "普通用户") },
    {
      title: "状态",
      dataIndex: "enabled",
      width: 80,
      render: (v: boolean, r) => (
        <Tooltip title={r.id === myId ? "当前登录的用户无法停用" : undefined}>
          <Switch size="small" checked={v} disabled={r.id === myId} onChange={(on) => run(on ? "启用" : "停用", () => usersApi.update(r.id, { enabled: on }), on ? "已启用" : "已停用")} />
        </Tooltip>
      ),
    },
    {
      title: "菜单权限",
      dataIndex: "permissions",
      width: 180,
      render: (v: string[] | undefined, r) => {
        if (isAdmin(r)) return <span className="muted">全部</span>;
        if (!v || v.length === 0) return <span className="cell-note">未勾选</span>;
        return (
          <Tooltip title={v.map(permTitle).join("、")}>
            <span className="ellipsis">{v.length} 项</span>
          </Tooltip>
        );
      },
    },
    {
      title: "应用权限",
      dataIndex: "apps",
      width: 160,
      render: (v: string[] | undefined, r) => {
        if (isAdmin(r)) return <span className="muted">全部应用</span>;
        if (!v || v.length === 0) return <span className="cell-note">未勾选</span>;
        return (
          <Tooltip title={v.join("、")}>
            <span className="ellipsis">{v.join("、")}</span>
          </Tooltip>
        );
      },
    },
    { title: "创建时间", dataIndex: "createdAt", width: 150, render: (v: string | null) => <span className="num">{fmtTime(v)}</span> },
    {
      title: "操作",
      key: "actions",
      width: 200,
      fixed: "right",
      render: (_, r) => (
        <span className="cell-actions">
          <Button size="small" type="link" onClick={() => open(r)}>
            修改
          </Button>
          <Button size="small" type="link" onClick={() => reset(r)}>
            重置密码
          </Button>
          <Popconfirm
            title="确认删除该用户？"
            description="该用户将立即无法登录，操作日志保留。"
            onConfirm={() => run("删除", () => usersApi.remove(r.id), "已删除")}
            okText="删除"
            okButtonProps={{ danger: true }}
            disabled={r.id === myId}
          >
            <Button size="small" type="link" danger disabled={r.id === myId}>
              删除
            </Button>
          </Popconfirm>
        </span>
      ),
    },
  ];

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">用户管理</h1>
        </div>
        <div className="page-actions">
          <Button icon={<ReloadOutlined />} onClick={reload}>
            刷新
          </Button>
          <Button type="primary" icon={<PlusOutlined />} onClick={() => open("new")}>
            新建用户
          </Button>
        </div>
      </div>

      {(error || list.error) && (
        <Alert
          className="notice"
          type="error"
          showIcon
          message={error || errorMessage(list.error, "用户列表加载失败")}
          action={
            <Button size="small" onClick={reload}>
              重试
            </Button>
          }
        />
      )}

      <div className="list-card">
        <div className="toolbar">
          <span className="filter">
            <span className="toolbar-label">用户名</span>
            <Input allowClear placeholder="按用户名搜索" value={draft} onChange={(e) => setDraft(e.target.value)} onPressEnter={search} style={{ width: 220 }} />
          </span>
          <Button type="primary" onClick={search}>
            查询
          </Button>
          <Button onClick={resetFilter}>重置</Button>
          <span className="toolbar-spacer" />
          <span className="toolbar-count">共 {total} 个</span>
        </div>
        <Table<AdminProfile>
          rowKey="id"
          size="middle"
          tableLayout="fixed"
          scroll={{ x: 1000 }}
          loading={list.loading}
          dataSource={rows}
          columns={columns}
          pagination={{
            current: page,
            pageSize,
            total,
            showSizeChanger: true,
            pageSizeOptions: PAGE_SIZE_OPTIONS,
            showTotal: (n) => `共 ${n} 个`,
            onChange: (p, s) => patch({ page: p > 1 ? String(p) : null, pageSize: s !== PAGE_SIZE ? String(s) : null }),
          }}
          locale={{ emptyText: keyword ? "无匹配的用户" : "暂无用户" }}
        />
      </div>

      <Modal
        title={editing === "new" ? "新建用户" : "修改用户"}
        open={!!editing}
        onCancel={() => setEditing(null)}
        onOk={() => form.submit()}
        okText="保存"
        confirmLoading={saving}
        destroyOnHidden
        width={620}
      >
        <Form form={form} layout="vertical" requiredMark={false} onFinish={save} disabled={saving}>
          <Form.Item name="userName" label="用户名" rules={[{ required: true, whitespace: true, message: "请输入用户名" }]}>
            <Input disabled={editing !== "new"} maxLength={32} autoComplete="off" />
          </Form.Item>
          {editingSelf ? (
            <Form.Item label="密码" extra="当前用户的密码在右上角头像菜单的「修改密码」中修改">
              <Input value="••••••••" disabled readOnly />
            </Form.Item>
          ) : (
            <Form.Item
              name="password"
              label="密码"
              rules={[
                ...(editing === "new" ? [{ required: true, whitespace: true, message: "请输入密码" }] : []),
                { pattern: /^\S*$/, message: "密码不得包含空白字符" },
              ]}
              extra={editing === "new" ? undefined : "留空则不修改；填写后修改密码，该用户需重新登录"}
            >
              <Input.Password autoComplete="new-password" />
            </Form.Item>
          )}
          <Form.Item name="role" label="角色" extra={role === "admin" ? "管理员拥有全部菜单权限和应用权限，无需勾选" : undefined}>
            <Select options={ROLES} />
          </Form.Item>
          {role !== "admin" && (
            <>
              <Form.Item name="permissions" label="菜单权限">
                <TreeSelect
                  treeCheckable
                  showCheckedStrategy={TreeSelect.SHOW_ALL}
                  treeDefaultExpandAll
                  listHeight={480}
                  placeholder="选择该用户可打开的菜单和可执行的操作"
                  treeData={PERM_TREE}
                  maxTagCount="responsive"
                  classNames={{ popup: { root: "perm-tree" } }}
                  tagRender={({ value, label, closable, onClose }) =>
                    // 勾选项较多时折叠显示的「+ N」也经过此处，该标签不含权限编号，仅有文本
                    typeof value === "string" ? (
                      <Tag closable={closable} onClose={onClose} bordered={false}>
                        {permTitle(value)}
                      </Tag>
                    ) : (
                      <Tag bordered={false}>{label}</Tag>
                    )
                    }
                />
              </Form.Item>
              <Form.Item name="apps" label="应用权限" extra="应用列表为已接入的应用；未接入的应用可直接输入名称">
                <Select
                  mode="tags"
                  tokenSeparators={[",", " "]}
                  placeholder="不选择则无法查看任何应用"
                  options={apps.map((a) => ({ value: a, label: a }))}
                  maxTagCount="responsive"
                />
              </Form.Item>
            </>
          )}
        </Form>
      </Modal>
    </div>
  );
}

// 已接入应用的名称：作为应用权限的候选项
function useAppNames() {
  const [apps, setApps] = useState<string[]>([]);
  useEffect(() => {
    appsApi
      .list()
      .then((rows) => setApps(rows.map((r) => r.app)))
      .catch(() => {});
  }, []);
  return apps;
}
