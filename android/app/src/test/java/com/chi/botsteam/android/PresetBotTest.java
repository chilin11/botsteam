package com.chi.botsteam.android;

import org.junit.Test;
import org.w3c.dom.Element;
import org.w3c.dom.NodeList;

import java.io.File;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import javax.xml.parsers.DocumentBuilderFactory;

import static org.junit.Assert.*;

public class PresetBotTest {
    private static Map<String, String> strings(String directory) throws Exception {
        File file = new File("src/main/res/" + directory + "/strings.xml");
        NodeList nodes = DocumentBuilderFactory.newInstance().newDocumentBuilder().parse(file).getElementsByTagName("string");
        Map<String, String> values = new HashMap<>();
        for (int i = 0; i < nodes.getLength(); i++) {
            Element el = (Element) nodes.item(i);
            if ("false".equals(el.getAttribute("translatable"))) continue;
            assertNull("duplicate resource " + el.getAttribute("name"), values.put(el.getAttribute("name"), el.getTextContent()));
        }
        return values;
    }

    private static List<String> arguments(String text) {
        Matcher args = Pattern.compile("%([1-9][0-9]*\\$)?[a-zA-Z]").matcher(text.replace("%%", ""));
        List<String> values = new ArrayList<>();
        while (args.find()) values.add(args.group());
        Collections.sort(values);
        return values;
    }

    @Test public void bothLanguagesHaveTheSameKeysAndFormatArguments() throws Exception {
        Map<String, String> en = strings("values"), zh = strings("values-zh");
        assertEquals(en.keySet(), zh.keySet());
        for (String key : en.keySet()) assertEquals(key, arguments(en.get(key)), arguments(zh.get(key)));
    }

    @Test public void matchOnlySeededNamesOfTheSameBot() throws Exception {
        String[][] cases = {
                {"bot_leader", "协调", "Coordinator", "Leader (团队主管)", "Leader", "协调员"},
                {"bot_architect", "架构", "Architect", "系统架构师", "架构师"},
                {"bot_designer", "设计", "Designer"},
                {"bot_frontend", "前端", "Frontend", "前端工程师", "高级前端", "前端开发", "进阶前端"},
                {"bot_backend_senior", "后端", "Backend", "高级后端工程师", "高级后端", "后端开发", "进阶后端"},
                {"bot_tester", "测试", "Tester"},
                {"bot_reviewer", "审查", "Reviewer", "代码审查员", "代码审查"},
        };
        Map<String, String> en = strings("values"), zh = strings("values-zh");
        for (String[] row : cases) {
            String id = row[0];
            assertEquals(row[1], zh.get(id)); assertEquals(row[2], en.get(id));
            PresetBot preset = PresetBot.forName(id, row[1]); assertNotNull(id, preset); assertEquals(id, preset.id);
            for (int i = 3; i < row.length; i++) assertSame(preset, PresetBot.forName(id, row[i]));
            for (String custom : new String[]{row[2], " " + row[1], "Team " + row[1], ""}) assertNull(PresetBot.forName(id, custom));
            assertNull(PresetBot.forName("custom", row[1]));
        }
        assertNull(PresetBot.forName("bot_backend_senior", "Senior Backend"));
        assertNull(PresetBot.forName("bot_frontend", "后端开发"));
        assertNull(PresetBot.forRole("bot_frontend", "Mobile engineer"));
    }
}
