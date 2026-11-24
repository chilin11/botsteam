package com.chi.botsteam.android;

import java.util.Arrays;
import java.util.List;

/** Match only names actually seeded for this ID, never an English-only display translation. */
enum PresetBot {
    LEADER("bot_leader", "leader", R.string.bot_leader, "Leader", "Leader (团队主管)", "协调员"),
    ARCHITECT("bot_architect", "architect", R.string.bot_architect, "系统架构师", "架构师"),
    ADVANCED_BACKEND("bot_backend_senior", "backend", R.string.bot_backend_senior, "高级后端", "高级后端工程师", "后端开发", "进阶后端"),
    BACKEND("bot_backend_junior", "backend", R.string.bot_backend_junior, "初级后端", "初级后端工程师", "后端支持", "后端开发"),
    ADVANCED_FRONTEND("bot_frontend", "frontend", R.string.bot_frontend, "高级前端", "前端工程师", "前端开发", "进阶前端"),
    FRONTEND("bot_frontend_junior", "frontend", R.string.bot_frontend_junior, "初级前端", "初级前端工程师", "前端支持", "前端开发"),
    REVIEWER("bot_reviewer", "reviewer", R.string.bot_reviewer, "代码审查员", "代码审查");

    private static final PresetBot[] PRESETS = values();
    final String id, role;
    final int label;
    private final List<String> names;

    PresetBot(String id, String role, int label, String... names) {
        this.id = id; this.role = role; this.label = label; this.names = Arrays.asList(names);
    }

    static PresetBot forName(String id, String stored) {
        for (PresetBot bot : PRESETS) if (bot.id.equals(id) && bot.names.contains(stored)) return bot;
        return null;
    }

    static PresetBot forRole(String id, String storedRole) {
        for (PresetBot bot : PRESETS) if (bot.id.equals(id) && bot.role.equals(storedRole)) return bot;
        return null;
    }
}
