import { useEffect, useState } from "react";
import { App as AntdApp, Alert, Button, Form, Input, Modal, Popconfirm, Select, Switch, Table, Tag, Tooltip, TreeSelect } from "antd";
import type { TableColumnsType } from "antd";
import { PlusOutlined, ReloadOutlined } from "@ant-design/icons";
import { appsApi, usersApi } from "@/api";
import { errorMessage } from "@/api/request";
import { DEFAULT_PERMS, PERM_PAGES, perm, permTitle } from "@/perms";
import { useAuthStore } from "@/stores";
import { fmtTime } from "@/utils/format";
import type { AdminProfile, UserInput } from "@/types/auth";
import "./users.scss";

const ROLES = [
  { value: "admin", label: "管理员" },
  { value: "user", label: "普通用户" },
];

const isAdmin = (r: AdminProfile) => r.role === "admin" || r.role === "";

// 一个普通用户的功能勾选：按页面分组的一棵树。页面那一层只是分组，不带勾选框；勾的是页面下面的功能
const PERM_TREE = PERM_PAGES.map((p) => ({
  title: p.title,
  value: p.key,
  checkable: false,
  selectable: false,
  children: p.actions.map((a) => ({ title: a.title, value: perm(p.key, a.key), isLeaf: true })),
}));

// 勾了页面下的某个功能，这个页面的「查看」也带上：不然进了页面什么也看不到
function withViews(checked: string[] = []): string[] {
  const out = new Set(checked);
  checked.forEach((id) => {
    const i = id.indexOf(":");
    if (id.slice(i + 1) !== "view") out.add(id.slice(0, i) + ":view");
  });
  return [...out];
}

// 重置密码时给一个 12 位的随机密码：只显示一次，由管理员交给对方
function randomPassword() {
  const chars = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789";
  const buf = new Uint8Array(12);
  crypto.getRandomValues(buf);
  return Array.from(buf, (b) => chars[b % chars.length]).join("");
}

export default function Users() {
  const { message } = AntdApp.useApp();
  const myId = useAuthStore((s) => s.user?.id);
  const [list, setList] = useState<AdminProfile[] | null>(null);
  const [error, setError] = useState("");
  const [keyword, setKeyword] = useState("");
  const [editing, setEditing] = useState<AdminProfile | "new" | null>(null);
  const [saving, setSaving] = useState(false);
  const [form] = Form.useForm<UserInput>();
  const role = Form.useWatch("role", form) ?? "user";
  // 改的是不是当前登录的这个账号：自己的密码不在这里改，改了会把自己踢下线
  const editingSelf = !!editing && editing !== "new" && editing.id === myId;

  const apps = useAppNames();

  const load = () => {
    usersApi
      .list()
      .then((rows) => {
        setList(rows);
        setError("");
      })
      .catch((err) => setError(errorMessage(err, "用户没取到")));
  };
  useEffect(load, []);

  // 打开新建或者修改的窗口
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
        // 修改时填了密码就一起改：对方所有的登录失效，要重新登录
        const pwd = v.password?.trim() ?? "";
        await usersApi.update(editing.id, pwd ? { ...payload, password: pwd } : payload);
        message.success(pwd ? "已保存，密码也改了：对方需要重新登录" : "已保存");
      }
      setEditing(null);
      load();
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
      load();
    } catch (err) {
      message.error(errorMessage(err, `${what}失败`));
    }
  };

  const reset = (who: AdminProfile) => {
    const pwd = randomPassword();
    Modal.confirm({
      title: `重置「${who.userName}」的密码`,
      content: "重置之后对方所有的登录都会失效，要重新登录。",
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
              <p className="muted">只显示这一次，请马上交给对方。</p>
            </div>
          ),
        });
      },
    });
  };

  const rows = (list ?? []).filter((r) => !keyword || r.userName.includes(keyword));

  const columns: TableColumnsType<AdminProfile> = [
    {
      title: "用户名",
      dataIndex: "userName",
      width: 150,
      render: (v: string, r) => (
        <span className="cell-inline">
          <span className="cell-main">{v}</span>
          {r.id === myId && <Tag bordered={false}>当前账号</Tag>}
        </span>
      ),
    },
    { title: "角色", dataIndex: "role", width: 80, render: (_: unknown, r) => (isAdmin(r) ? "管理员" : "普通用户") },
    {
      title: "状态",
      dataIndex: "enabled",
      width: 80,
      render: (v: boolean, r) => (
        <Tooltip title={r.id === myId ? "不能停用当前登录的账号" : undefined}>
          <Switch size="small" checked={v} disabled={r.id === myId} onChange={(on) => run("停用", () => usersApi.update(r.id, { enabled: on }), on ? "已启用" : "已停用")} />
        </Tooltip>
      ),
    },
    {
      title: "菜单权限",
      dataIndex: "permissions",
      width: 180,
      render: (v: string[] | undefined, r) => {
        if (isAdmin(r)) return <span className="muted">全部</span>;
        if (!v || v.length === 0) return <span className="cell-note">没有勾选</span>;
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
        if (!v || v.length === 0) return <span className="cell-note">没有勾选</span>;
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
            title="删除这个用户？"
            description="它马上不能再登录，做过的操作记录留着。"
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
          <p className="page-sub">登录控制台的账号。管理员有全部菜单权限和应用权限；普通用户按勾选来</p>
        </div>
        <div className="page-actions">
          <Button icon={<ReloadOutlined />} onClick={load}>
            刷新
          </Button>
          <Button type="primary" icon={<PlusOutlined />} onClick={() => open("new")}>
            新建用户
          </Button>
        </div>
      </div>

      {error && (
        <Alert className="notice" type="error" showIcon message={error} action={<Button size="small" onClick={load}>重试</Button>} />
      )}

      <div className="list-card">
        <div className="toolbar">
          <span className="toolbar-label">用户名</span>
          <Input allowClear placeholder="按用户名找" value={keyword} onChange={(e) => setKeyword(e.target.value.trim())} style={{ width: 220 }} />
          <span className="toolbar-spacer" />
          <span className="toolbar-count">共 {(list ?? []).length} 个</span>
        </div>
        <Table<AdminProfile>
          rowKey="id"
          size="middle"
          tableLayout="fixed"
          scroll={{ x: 1000 }}
          loading={list === null && !error}
          dataSource={rows}
          columns={columns}
          pagination={false}
          locale={{ emptyText: keyword ? "没有匹配的用户" : "还没有用户" }}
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
          <Form.Item name="userName" label="用户名" rules={[{ required: true, whitespace: true, message: "给这个账号起个名字" }]}>
            <Input disabled={editing !== "new"} maxLength={32} autoComplete="off" />
          </Form.Item>
          {editingSelf ? (
            <Form.Item label="密码" extra="自己的密码在右上角头像菜单的「修改密码」里改">
              <Input value="••••••••" disabled readOnly />
            </Form.Item>
          ) : (
            <Form.Item
              name="password"
              label="密码"
              rules={[
                ...(editing === "new" ? [{ required: true, whitespace: true, message: "设置一个密码" }] : []),
                { pattern: /^\S*$/, message: "密码里不能有空白字符" },
              ]}
              extra={editing === "new" ? undefined : "不填就不改。填了就改密码，对方需要重新登录"}
            >
              <Input.Password autoComplete="new-password" />
            </Form.Item>
          )}
          <Form.Item name="role" label="角色" extra={role === "admin" ? "管理员有全部菜单权限和应用权限，不用再勾" : undefined}>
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
                  placeholder="勾上这个账号能打开的菜单、能做的操作"
                  treeData={PERM_TREE}
                  maxTagCount="responsive"
                  classNames={{ popup: { root: "perm-tree" } }}
                  tagRender={({ value, label, closable, onClose }) =>
                    // 勾多了折起来的那个「+ N」也走这里，它没有编号，只有一段文字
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
              <Form.Item name="apps" label="应用权限" extra="应用清单是接入进来的应用。还没接入的应用可以直接敲名字">
                <Select
                  mode="tags"
                  tokenSeparators={[",", " "]}
                  placeholder="不勾就什么应用都看不到"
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

// 接入进来的应用的名字：勾应用时备选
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
