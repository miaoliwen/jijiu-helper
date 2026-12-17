# -*- coding: utf-8 -*-
"""江苏省学校急救教育智慧平台 - 在线自测助手（GUI 版）

流程：登录 -> 查询今日次数 -> 获取试卷（服务端随卷下发答案键）-> 校验 -> 人工确认 -> 逐题暂存 -> 交卷
规则：答案键校验不通过时禁止交卷；交卷前弹窗人工确认。
依赖：requests、pycryptodome（pip install requests pycryptodome）
运行：python jijiu_exam_gui.py
"""
import base64
import json
import os
import string
import sys
import threading
import time
import tkinter as tk
from datetime import datetime
from tkinter import messagebox, scrolledtext, ttk

import requests
import urllib3
from Crypto.Cipher import AES
from Crypto.Util.Padding import pad

urllib3.disable_warnings()

BASE = "https://jijiu.jshvc.edu.cn"
AES_KEY = b"B5B40C6EF9B9187D"  # 平台前端 base.js 内置密钥，登录参数 AES-128-ECB/PKCS7
UA = ("Mozilla/5.0 (iPhone; CPU iPhone OS 16_0 like Mac OS X) "
      "AppleWebKit/605.1.15 (KHTML, like Gecko) Version/16.0 Mobile/15E148 Safari/604.1")
HEADERS = {
    "User-Agent": UA,
    "X-Requested-With": "XMLHttpRequest",
    "Referer": BASE + "/MobileHome/theoryTest",
}
TYPE_NAME = {1: "单选/判断", 2: "多选"}
# 打包成 exe 后 __file__ 位于临时解压目录，records 要落在 exe 旁边
if getattr(sys, "frozen", False):
    _APP_DIR = os.path.dirname(os.path.abspath(sys.executable))
else:
    _APP_DIR = os.path.dirname(os.path.abspath(__file__))
RECORD_DIR = os.path.join(_APP_DIR, "records")


class SessionExpired(Exception):
    pass


def encrypt_pwd(pwd: str) -> str:
    cipher = AES.new(AES_KEY, AES.MODE_ECB)
    return base64.b64encode(cipher.encrypt(pad(pwd.encode("utf-8"), 16))).decode()


def validate_paper(paper: dict):
    """校验试卷答案键，返回 (plan, problems)。plan 为提交用列表。"""
    qs = paper.get("data") or []
    plan, problems = [], []
    for i, q in enumerate(qs, start=1):
        opts = (q.get("Answer") or "").split("&")
        ta = (q.get("TrueAnswer") or "").strip().upper()
        letters = list(ta)
        if not ta:
            problems.append(f"第{i}题 TrueAnswer 为空")
        if any(ch not in string.ascii_uppercase for ch in letters):
            problems.append(f"第{i}题 TrueAnswer 含非法字符: {ta!r}")
        if any(ord(ch) - 64 > len(opts) for ch in letters):
            problems.append(f"第{i}题 TrueAnswer 越界(仅{len(opts)}个选项): {ta!r}")
        if len(set(letters)) != len(letters):
            problems.append(f"第{i}题 TrueAnswer 有重复字母: {ta!r}")
        plan.append({"index": i, "Id": q["Id"], "TypeId": q["TypeId"],
                     "Question": q.get("Question") or "", "Answer": ta,
                     "OptionCount": len(opts)})
    return plan, problems


class ExamApp:
    def __init__(self, root: tk.Tk):
        self.root = root
        root.title("急救教育平台 · 在线自测助手")
        root.geometry("860x640")
        root.minsize(760, 560)

        self.session = requests.Session()
        self.session.verify = False
        self.session.headers.update(HEADERS)
        self.logged_in = False
        self.user_name = ""
        self.paper_id = None
        self.plan = []
        self.submitting = False

        self._build_ui()

    # ---------- UI ----------
    def _build_ui(self):
        pad_kw = {"padx": 8, "pady": 4}

        top = ttk.LabelFrame(self.root, text="账号（理论自测账号）")
        top.pack(fill="x", **pad_kw)
        ttk.Label(top, text="账号").grid(row=0, column=0, padx=6, pady=6, sticky="e")
        self.ent_user = ttk.Entry(top, width=24)
        self.ent_user.grid(row=0, column=1, padx=4, pady=6)
        ttk.Label(top, text="密码").grid(row=0, column=2, padx=6, pady=6, sticky="e")
        self.ent_pwd = ttk.Entry(top, width=28, show="*")
        self.ent_pwd.grid(row=0, column=3, padx=4, pady=6)
        self.btn_login = ttk.Button(top, text="登录", command=self.on_login)
        self.btn_login.grid(row=0, column=4, padx=8, pady=6)
        self.lbl_user = ttk.Label(top, text="未登录", foreground="#888")
        self.lbl_user.grid(row=0, column=5, padx=8)

        mid = ttk.LabelFrame(self.root, text="考试操作")
        mid.pack(fill="x", **pad_kw)
        self.btn_fetch = ttk.Button(mid, text="获取试卷", command=self.on_fetch, state="disabled")
        self.btn_fetch.pack(side="left", padx=8, pady=8)
        self.btn_submit = ttk.Button(mid, text="交卷", command=self.on_submit, state="disabled")
        self.btn_submit.pack(side="left", padx=8, pady=8)
        self.lbl_paper = ttk.Label(mid, text="试卷：—")
        self.lbl_paper.pack(side="left", padx=16)
        self.lbl_score = ttk.Label(mid, text="", foreground="#0a7d32", font=("Microsoft YaHei", 11, "bold"))
        self.lbl_score.pack(side="left", padx=16)

        cols = ("idx", "type", "ans", "question")
        frame = ttk.LabelFrame(self.root, text="试卷预览（答案为服务端下发答案键）")
        frame.pack(fill="both", expand=True, **pad_kw)
        self.tree = ttk.Treeview(frame, columns=cols, show="headings", height=14)
        for col, text, w, anchor in (
            ("idx", "#", 46, "center"),
            ("type", "题型", 80, "center"),
            ("ans", "答案", 70, "center"),
            ("question", "题干", 560, "w"),
        ):
            self.tree.heading(col, text=text)
            self.tree.column(col, width=w, anchor=anchor)
        vsb = ttk.Scrollbar(frame, orient="vertical", command=self.tree.yview)
        self.tree.configure(yscrollcommand=vsb.set)
        self.tree.pack(side="left", fill="both", expand=True, padx=(6, 0), pady=6)
        vsb.pack(side="right", fill="y", pady=6)

        logf = ttk.LabelFrame(self.root, text="日志")
        logf.pack(fill="both", **pad_kw)
        self.txt_log = scrolledtext.ScrolledText(logf, height=8, font=("Consolas", 9))
        self.txt_log.pack(fill="both", expand=True, padx=6, pady=6)

    def ui(self, fn):
        self.root.after(0, fn)

    def log(self, msg: str):
        line = f"[{datetime.now():%H:%M:%S}] {msg}\n"

        def _append():
            self.txt_log.configure(state="normal")
            self.txt_log.insert("end", line)
            self.txt_log.see("end")
            self.txt_log.configure(state="disabled")
        self.ui(_append)

    # ---------- API ----------
    def api(self, method: str, path: str, **kw):
        r = self.session.request(method, BASE + path, timeout=30, **kw)
        try:
            data = r.json()
        except ValueError:
            raise RuntimeError(f"{path} 返回非JSON (HTTP {r.status_code})")
        if data.get("code") == 407:
            raise SessionExpired()
        return data

    # ---------- 动作 ----------
    def on_login(self):
        user = self.ent_user.get().strip()
        pwd = self.ent_pwd.get().strip()
        if not user or not pwd:
            messagebox.showwarning("提示", "请输入账号和密码")
            return
        self.btn_login.configure(state="disabled")

        def worker():
            try:
                self.session.get(BASE + "/MobileHome/testOnline", timeout=30)
                resp = self.api("POST", "/ApiTheory/UserCheckLogin",
                                data={"UserName": encrypt_pwd(user),
                                      "UserPwd": encrypt_pwd(pwd)})
                if str(resp.get("code")) != "200":
                    self.ui(lambda: messagebox.showerror("登录失败", resp.get("msg") or "账号或密码错误"))
                    self.log(f"登录失败：{resp.get('msg')}")
                    return
                d = resp.get("data") or {}
                self.logged_in = True
                self.user_name = d.get("RealName", user)
                quota = self.api("GET", "/ApiTheory/VerifyDailyAnswerNumber")
                quota_yes = quota.get("data") == "yes"

                def update():
                    self.lbl_user.configure(text=f"{self.user_name} · {d.get('SchoolName', '')}",
                                            foreground="#0a7d32")
                    self.btn_fetch.configure(state="normal")
                    self.log(f"登录成功：{self.user_name}（{d.get('SchoolName', '')}）")
                    self.log(f"今日答题次数：{'可用' if quota_yes else '已用完'}")
                    if not quota_yes:
                        messagebox.showwarning("提示", "已到达今日答题次数上限")
                self.ui(update)
            except Exception as e:
                self.log(f"登录异常：{e}")
                self.ui(lambda: messagebox.showerror("错误", str(e)))
            finally:
                self.ui(lambda: self.btn_login.configure(state="normal"))

        threading.Thread(target=worker, daemon=True).start()

    def on_fetch(self):
        if not self.logged_in:
            return
        self.btn_fetch.configure(state="disabled")

        def worker():
            try:
                resp = self.api("GET", "/ApiTheory/getTheoryPractice")
                if str(resp.get("code")) != "200":
                    self.log(f"取卷失败：{resp.get('msg')}")
                    self.ui(lambda: messagebox.showerror("取卷失败", resp.get("msg") or ""))
                    return
                paper_id = resp.get("otherdata")
                plan, problems = validate_paper(resp)
                self.log(f"获取试卷 {paper_id}：{len(plan)} 题，"
                         f"多选 {sum(1 for p in plan if p['TypeId'] == 2)} 题")

                def update():
                    self.paper_id, self.plan = paper_id, plan
                    for row in self.tree.get_children():
                        self.tree.delete(row)
                    for p in plan:
                        self.tree.insert("", "end", values=(
                            p["index"], TYPE_NAME.get(p["TypeId"], p["TypeId"]),
                            p["Answer"], p["Question"]))
                    self.lbl_paper.configure(text=f"试卷：{paper_id}（{len(plan)} 题）")
                    if problems:
                        self.btn_submit.configure(state="disabled")
                        messagebox.showerror("答案键校验未通过，禁止交卷", "\n".join(problems[:10]))
                        self.log("答案键校验未通过：" + "；".join(problems[:5]))
                    else:
                        self.btn_submit.configure(state="normal")
                        self.log("答案键校验通过，可以交卷")
                self.ui(update)

                os.makedirs(RECORD_DIR, exist_ok=True)
                stamp = datetime.now().strftime("%Y%m%d_%H%M%S")
                with open(os.path.join(RECORD_DIR, f"paper_{stamp}.json"), "w", encoding="utf-8") as f:
                    json.dump(resp, f, ensure_ascii=False, indent=1)
            except SessionExpired:
                self._session_expired()
            except Exception as e:
                self.log(f"取卷异常：{e}")
                self.ui(lambda: messagebox.showerror("错误", str(e)))
            finally:
                self.ui(lambda: self.btn_fetch.configure(state="normal"))

        threading.Thread(target=worker, daemon=True).start()

    def on_submit(self):
        if self.submitting or not self.plan or not self.paper_id:
            return
        quota = self._quota_check()
        if not quota:
            messagebox.showwarning("提示", "今日答题次数不可用，停止交卷")
            return
        if not messagebox.askyesno(
                "确认交卷",
                f"试卷 {self.paper_id}，共 {len(self.plan)} 题，答案已按服务端答案键填好。\n"
                f"交卷后不可修改，确认提交？"):
            return
        self.submitting = True
        self.btn_submit.configure(state="disabled")
        self.btn_fetch.configure(state="disabled")

        def worker():
            try:
                self.log(f"逐题暂存 {len(self.plan)} 题 ...")
                for i, p in enumerate(self.plan, 1):
                    resp = self.api("POST", "/ApiTheory/CacheTheoryPractice",
                                    data={"TheoryTestId": self.paper_id,
                                          "QuestionsId": p["Id"],
                                          "Answer": p["Answer"]})
                    if str(resp.get("code")) != "200":
                        raise RuntimeError(f"第{i}题暂存失败：{resp.get('msg')}")
                    time.sleep(0.25)
                self.log("暂存完成，提交试卷 ...")

                body = {"Id": self.paper_id,
                        "submitPaper": [{"Id": p["Id"], "index": p["index"],
                                         "Answer": p["Answer"]} for p in self.plan]}
                resp = self.api("POST", "/ApiTheory/TheoryPracticeSubmit", data=json.dumps(body),
                                headers={"Content-Type": "application/json"})
                if str(resp.get("code")) != "1":
                    raise RuntimeError(f"交卷失败：{resp.get('msg')}")
                d = resp.get("data") or {}
                score = d.get("Score")
                self.log(f"交卷成功：得分 {score}，对 {d.get('TrueCount')} 题，"
                         f"错 {d.get('ErrorCount')} 题（回执 Theory_TestId={d.get('Theory_TestId')}）")

                stamp = datetime.now().strftime("%Y%m%d_%H%M%S")
                os.makedirs(RECORD_DIR, exist_ok=True)
                with open(os.path.join(RECORD_DIR, f"result_{stamp}.json"), "w", encoding="utf-8") as f:
                    json.dump(resp, f, ensure_ascii=False, indent=1)

                def update():
                    self.lbl_score.configure(text=f"得分：{score}")
                    messagebox.showinfo("交卷成功", f"得分：{score}\n"
                                                    f"正确 {d.get('TrueCount')} 题 / 错误 {d.get('ErrorCount')} 题")
                self.ui(update)
            except SessionExpired:
                self._session_expired()
            except Exception as e:
                self.log(f"交卷异常：{e}")
                self.ui(lambda: messagebox.showerror("错误", str(e)))
            finally:
                self.submitting = False
                self.ui(lambda: (self.btn_submit.configure(state="disabled"),
                                 self.btn_fetch.configure(state="normal")))

        threading.Thread(target=worker, daemon=True).start()

    # ---------- 辅助 ----------
    def _quota_check(self) -> bool:
        try:
            resp = self.api("GET", "/ApiTheory/VerifyDailyAnswerNumber")
            return resp.get("data") == "yes"
        except Exception as e:
            self.log(f"次数查询失败：{e}")
            return False

    def _session_expired(self):
        self.logged_in = False

        def update():
            self.btn_fetch.configure(state="disabled")
            self.btn_submit.configure(state="disabled")
            self.lbl_user.configure(text="未登录", foreground="#888")
            messagebox.showwarning("登录过期", "登录已过期，请重新登录")
        self.ui(update)
        self.log("登录过期（407）")


if __name__ == "__main__":
    root = tk.Tk()
    try:
        ttk.Style().theme_use("vista")
    except tk.TclError:
        pass
    ExamApp(root)
    root.mainloop()
