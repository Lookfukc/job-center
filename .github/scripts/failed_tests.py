#!/usr/bin/env python3
"""把 surefire 报告里没过的用例写成 GitHub Actions 的注解。

测试没过时，失败的用例名和原因会直接显示在运行页面上，不用翻整份日志。
GitHub 每一步最多保留 10 条错误注解，超出的部分只在最后一条里报个数，
完整的报告要另外上传。

用法：python3 .github/scripts/failed_tests.py <surefire-reports 目录>
"""

import pathlib
import sys
import xml.etree.ElementTree as ET

MAX = 10  # 每一步最多显示的错误注解数


def one_line(text, limit):
    """压成一行并截断到 limit 个字符，注解里不能有换行。"""
    text = " ".join((text or "").split())
    if len(text) <= limit:
        return text
    return text[: limit - 1] + "…"


def main():
    if len(sys.argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    reports = pathlib.Path(sys.argv[1])
    failed = []
    for report in sorted(reports.glob("TEST-*.xml")):
        try:
            root = ET.parse(report).getroot()
        except ET.ParseError as err:
            print(f"::warning::{report.name} 读不出来：{err}")
            continue
        for case in root.iter("testcase"):
            problem = next((c for c in case if c.tag in ("failure", "error")), None)
            if problem is not None:
                failed.append((case, problem))

    if not failed:
        print("::error::测试这一步失败了，但 surefire 报告里没有记录到失败的用例，请看上面的日志")
        return 0

    for case, problem in failed[:MAX]:
        name = f"{case.get('classname', '')}.{case.get('name', '')}"
        # 注解的 title 里不能有逗号
        title = one_line(name.replace(",", " "), 120)
        reason = one_line(problem.get("message") or problem.text, 700)
        source = "sdk/java/src/test/java/" + case.get("classname", "").replace(".", "/") + ".java"
        print(f"::error file={source},title={title}::{reason}")
    if len(failed) > MAX:
        print(f"::error::一共 {len(failed)} 个用例没过，这里只列出前 {MAX} 个，完整的报告在上传的测试报告里")
    return 0


if __name__ == "__main__":
    sys.exit(main())
