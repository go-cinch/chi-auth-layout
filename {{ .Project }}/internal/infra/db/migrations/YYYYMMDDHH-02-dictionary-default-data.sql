-- +migrate Up
-- Seed captcha dictionaries, deduplicated UI preferences and timezones.
INSERT INTO t_dictionary (dictionary_key, name, value, description, enabled) VALUES (
    'POINT_CAPTCHA_ENGLISH_CHARACTERS',
    'Point Captcha English Characters',
    $json$["A","B","C","D","E","F","G","H","I","J","K","L","M","N","O","P","Q","R","S","T","U","V","W","X","Y","Z","0","1","2","3","4","5","6","7","8","9"]$json$::JSONB,
    'Uppercase English letters and digits available to point captcha challenges.',
    TRUE
);

INSERT INTO t_dictionary (dictionary_key, name, value, description, enabled) VALUES (
    'POINT_CAPTCHA_CHINESE_CHARACTERS',
    'Point Captcha Chinese Characters',
    $json$["啊","挨","皑","艾","鞍","俺","胺","盎","翱","奥","捌","笆","拔","把","罢","百","拜","班","颁","拌","办","帮","绑","镑","胞","剥","堡","报","爆","悲","背","狈","被","本","甭","逼","笔","蓖","毖","闭","辟","避","编","变","辫","彪","憋","斌","摈","柄","炳","菠","波","铂","帛","渤","卜","不","簿","猜","财","彩","餐","惭","舱","操","曹","侧","蹭","茶","搽","诧","搀","谗","产","猖","长","敞","倡","朝","吵","撤","澈","尘","陈","称","成","惩","逞","痴","池","耻","赤","充","崇","畴","筹","丑","出","锄","楚","搐","川","传","疮","闯","捶","春","淳","绰","雌","瓷","赐","囱","凑","簇","窜","脆","翠","寸","措","达","大","傣","代","逮","丹","掸","但","弹","党","刀","岛","稻","德","蹬","瞪","低","笛","翟","地","弟","掂","点","电","惦","碉","凋","钓","碟","叠","钉","锭","东","动","冻","抖","逗","毒","堵","杜","渡","锻","堆","对","敦","盾","多","躲","剁","峨","讹","厄","饿","耳","二","罚","阀","帆","矾","凡","范","泛","肪","妨","放","飞","吠","沸","吩","坟","奋","愤","枫","风","冯","奉","夫","扶","氟","服","福","抚","斧","腐","覆","付","负","妇","噶","概","干","竿","感","冈","肛","杠","高","搞","哥","鸽","割","蛤","个","跟","庚","梗","恭","公","巩","共","苟","购","菇","沽","古","股","固","剐","乖","关","观","惯","广","圭","龟","诡","跪","滚","郭","过","海","骇","韩","寒","翰","憾","汉","航","毫","号","荷","禾","盒","涸","贺","痕","哼","恒","虹","宏","侯","候","忽","葫","糊","唬","户","华","划","徊","欢","还","唤","涣","慌","蝗","惶","恍","辉","蛔","慧","贿","汇","绘","魂","活","或","货","基","积","迹","姬","吉","籍","疾","级","脊","冀","剂","寂","既","继","夹","荚","甲","价","歼","笺","兼","缄","碱","简","减","践","箭","剑","溅","姜","疆","讲","降","焦","浇","搅","侥","饺","教","叫","接","阶","桔","竭","解","芥","疥","筋","今","锦","靳","烬","荆","睛","惊","井","静","镜","竟","窘","玖","灸","救","咎","拘","居","咀","聚","具","锯","炬","娟","绢","抉","觉","均","君","竣","喀","开","慨","勘","康","抗","拷","坷","磕","咳","刻","肯","坑","孔","扣","哭","库","挎","筷","宽","狂","旷","岿","魁","愧","捆","廓","喇","辣","赖","拦","澜","览","滥","廊","捞","老","烙","雷","累","擂","棱","梨","狸","理","礼","栗","砾","傈","立","力","联","镰","帘","恋","凉","良","晾","聊","寥","了","料","劣","磷","邻","赁","菱","伶","灵","另","榴","刘","柳","咙","垄","娄","陋","颅","卤","碌","鹿","录","吕","履","氯","滤","孪","掠","伦","纶","罗","骡","骆","麻","马","埋","迈","馒","曼","芒","忙","茅","铆","帽","玫","酶","眉","美","媚","们","盟","孟","糜","弥","泌","棉","免","缅","瞄","庙","民","敏","螟","命","蘑","摩","末","沫","谋","牡","母","募","睦","哪","那","乃","南","挠","闹","内","霓","拟","腻","拈","捻","鸟","聂","镍","狞","泞","钮","农","怒","疟","糯","鸥","偶","爬","琶","徘","潘","畔","乓","胖","炮","呸","裴","佩","砰","彭","硼","鹏","砒","劈","脾","匹","譬","骗","票","拼","聘","萍","评","泼","魄","扑","葡","埔","浦","期","妻","漆","棋","崎","祈","起","启","气","泣","恰","钎","签","黔","前","谴","歉","羌","强","敲","乔","撬","俏","且","侵","勤","禽","轻","清","情","庆","丘","囚","区","屈","取","去","醛","拳","劝","却","雀","燃","瓤","让","惹","人","任","纫","戎","融","容","柔","儒","乳","褥","瑞","若","萨","塞","伞","丧","嫂","涩","砂","纱","筛","苫","煽","擅","汕","墒","晌","梢","芍","少","奢","舍","慑","设","伸","绅","婶","慎","甥","省","圣","施","尸","拾","蚀","矢","驶","士","拭","是","适","饰","室","手","寿","瘦","梳","叔","疏","熟","署","属","树","墅","恕","衰","栓","爽","税","舜","朔","嘶","丝","嗣","似","耸","宋","艘","苏","速","溯","酸","虽","髓","遂","损","梭","索","他","獭","胎","台","态","贪","檀","谭","袒","炭","堂","唐","淌","涛","桃","陶","藤","梯","提","啼","惕","天","甜","腆","眺","帖","汀","亭","通","同","桶","统","头","突","涂","吐","推","褪","臀","脱","驼","唾","洼","袜","弯","丸","挽","惋","腕","枉","望","巍","韦","唯","维","伟","纬","畏","位","慰","温","纹","问","挝","窝","握","钨","屋","梧","武","舞","戊","物","误","西","嘻","牺","悉","熄","犀","席","铣","戏","匣","暇","下","掀","鲜","贤","涎","险","腺","宪","相","箱","翔","想","巷","象","削","消","晓","肖","楔","鞋","携","谐","蟹","谢","芯","新","衅","惺","型","醒","姓","匈","熊","朽","袖","需","须","酗","畜","绪","喧","玄","绚","穴","勋","询","殉","逊","押","丫","崖","哑","焉","淹","蜒","颜","沿","衍","燕","唁","宴","央","扬","洋","仰","漾","瑶","窑","舀","耀","爷","页","曳","液","揖","衣","移","疑","彝","已","艺","邑","臆","亦","忆","溢","译","绎","殷","姻","寅","隐","婴","缨","荧","盈","映","佣","雍","泳","勇","优","由","油","友","釉","迂","榆","余","鱼","隅","与","语","域","遇","愈","誉","预","鸳","垣","辕","猿","远","院","跃","月","耘","陨","酝","匝","栽","载","攒","脏","糟","早","噪","燥","则","增","扎","轧","眨","乍","斋","寨","詹","斩","蘸","站","樟","张","丈","胀","招","赵","肇","哲","者","浙","甄","针","疹","镇","睁","怔","政","郑","支","肢","织","植","侄","趾","志","至","峙","稚","滞","中","衷","重","周","诌","帚","昼","蛛","诸","烛","嘱","助","铸","祝","拽","撰","桩","撞","锥","缀","捉","琢","着","咨","滋","仔","自","棕","综","走","足","诅","钻","最","昨","做"]$json$::JSONB,
    'One thousand common simplified Chinese characters sampled from the GB2312 level-one repertoire.',
    TRUE
);

-- Shared PC UI preference defaults; individual PC clients store only sparse overrides merged over this base.
INSERT INTO t_dictionary (dictionary_key, name, value, description, enabled) VALUES (
    'UI_PREFERENCES_PC_BASE',
    'PC default UI preferences base',
    $json${
    "app": {
        "layout": "sidebar-nav",
        "watermark": false,
        "dynamic_title": true,
        "color_gray_mode": false,
        "color_weak_mode": false,
        "content_compact": "wide",
        "auth_page_layout": "panel-right",
        "watermark_content": "",
        "enable_check_updates": true,
        "enable_copy_preferences": true,
        "preferences_button_position": "auto",
        "enable_sticky_preferences_navigation_bar": true
    },
    "theme": {
        "mode": "dark",
        "radius": "0.25",
        "font_size": 16,
        "builtin_type": "default",
        "color_primary": "hsl(212 100% 45%)",
        "semi_dark_header": false,
        "semi_dark_sidebar": false,
        "semi_dark_sidebar_sub": false
    },
    "custom": {
        "report_title": "",
        "default_table_size": 20,
        "enable_form_fullscreen": true
    },
    "footer": {
        "fixed": false,
        "enable": false
    },
    "header": {
        "mode": "fixed",
        "enable": true,
        "menu_align": "start"
    },
    "tabbar": {
        "enable": true,
        "persist": true,
        "draggable": true,
        "max_count": 0,
        "show_icon": true,
        "show_more": true,
        "wheelable": true,
        "style_type": "chrome",
        "show_maximize": true,
        "visit_history": true,
        "middle_click_to_close": false
    },
    "widget": {
        "order": [
            "globalSearch",
            "preferences",
            "themeToggle",
            "languageToggle",
            "timezone",
            "fullscreen",
            "refresh",
            "notification",
            "lockScreenBtn",
            "logoutBtn"
        ],
        "logout_button_position": "user-dropdown",
        "refresh_button_position": "none",
        "timezone_button_position": "header",
        "fullscreen_button_position": "header",
        "lock_screen_button_position": "header",
        "notification_button_position": "header",
        "theme_toggle_button_position": "header",
        "global_search_button_position": "header",
        "language_toggle_button_position": "header"
    },
    "sidebar": {
        "width": 224,
        "enable": true,
        "hidden": false,
        "collapsed": false,
        "draggable": true,
        "fixed_button": true,
        "extra_collapse": false,
        "expand_on_hover": true,
        "collapsed_button": true,
        "auto_activate_child": false,
        "collapsed_show_title": false
    },
    "copyright": {
        "icp": "",
        "date": "",
        "enable": true,
        "icp_link": "",
        "company_name": "{{ (fromJSON .Computed.brand).slug }}",
        "setting_show": true,
        "company_site_link": "https://{{ .Computed.brand_domain_final }}"
    },
    "breadcrumb": {
        "enable": true,
        "show_home": false,
        "show_icon": true,
        "style_type": "normal",
        "hide_only_one": false
    },
    "navigation": {
        "split": true,
        "accordion": true,
        "style_type": "rounded"
    },
    "transition": {
        "name": "fade-slide",
        "enable": true,
        "loading": true,
        "progress": true
    },
    "shortcut_keys": {
        "enable": true,
        "global_escape": false,
        "global_logout": true,
        "global_search": true,
        "global_lock_screen": true
    }
}$json$::JSONB,
    'Complete baseline UI preferences shared by PC administration clients. Individual PC client dictionaries store only sparse overrides. An empty copyright date uses the current year. Language and timezone are stored separately in metadata.language and metadata.timezone.',
    TRUE
);

INSERT INTO t_dictionary (dictionary_key, name, value, description, enabled) VALUES (
    'UI_PREFERENCES_VBEN_PC',
    'Vben PC default preferences',
    $json${}$json$::JSONB,
    'Vben PC overrides over UI_PREFERENCES_PC_BASE. Empty object inherits the full PC baseline.',
    TRUE
);

INSERT INTO t_dictionary (dictionary_key, name, value, description, enabled) VALUES (
    'UI_PREFERENCES_ART_PC',
    'Art PC default preferences',
    $json${
    "theme": {
        "radius": "0.5",
        "color_primary": "#5d87ff"
    }
}$json$::JSONB,
    'Art Element Plus desktop overrides over UI_PREFERENCES_PC_BASE.',
    TRUE
);

INSERT INTO t_dictionary (dictionary_key, name, value, description, enabled) VALUES (
    'UI_PREFERENCES_SHADCN_PC',
    'shadcn React PC default preferences',
    $json${
    "theme": {
        "mode": "auto",
        "radius": "0.5",
        "builtin_type": "vercel"
    },
    "footer": {
        "enable": true
    }
}$json$::JSONB,
    'Desktop overrides over UI_PREFERENCES_PC_BASE for the shadcn React administration interface.',
    TRUE
);

INSERT INTO t_dictionary (dictionary_key, name, value, description, enabled) VALUES (
    'UI_PREFERENCES_TAIL_PC',
    'TailAdmin React PC default preferences',
    $json${
    "app": {
        "auth_page_layout": "panel-left"
    },
    "theme": {
        "mode": "light",
        "radius": "0.75",
        "color_primary": "#465fff"
    },
    "footer": {
        "enable": true
    },
    "sidebar": {
        "width": 290
    }
}$json$::JSONB,
    'Desktop overrides over UI_PREFERENCES_PC_BASE for the TailAdmin React administration interface.',
    TRUE
);

INSERT INTO t_dictionary (dictionary_key, name, value, description, enabled) VALUES (
    'TIMEZONE_OPTIONS',
    'Common timezones',
    $json${
    "items": [
        {
            "name": {
                "en-US": "Shanghai",
                "zh-CN": "上海"
            },
            "sort": 0,
            "value": "Asia/Shanghai",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Coordinated Universal Time",
                "zh-CN": "协调世界时"
            },
            "sort": 1,
            "value": "Etc/UTC",
            "region": "Other",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Hong Kong",
                "zh-CN": "香港"
            },
            "sort": 2,
            "value": "Asia/Hong_Kong",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Taipei",
                "zh-CN": "台北"
            },
            "sort": 3,
            "value": "Asia/Taipei",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Singapore",
                "zh-CN": "新加坡"
            },
            "sort": 4,
            "value": "Asia/Singapore",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Tokyo",
                "zh-CN": "东京"
            },
            "sort": 5,
            "value": "Asia/Tokyo",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Seoul",
                "zh-CN": "首尔"
            },
            "sort": 6,
            "value": "Asia/Seoul",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Bangkok",
                "zh-CN": "曼谷"
            },
            "sort": 7,
            "value": "Asia/Bangkok",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Jakarta",
                "zh-CN": "雅加达"
            },
            "sort": 8,
            "value": "Asia/Jakarta",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Kolkata",
                "zh-CN": "加尔各答"
            },
            "sort": 9,
            "value": "Asia/Kolkata",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Kathmandu",
                "zh-CN": "加德满都"
            },
            "sort": 10,
            "value": "Asia/Kathmandu",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Dubai",
                "zh-CN": "迪拜"
            },
            "sort": 11,
            "value": "Asia/Dubai",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Riyadh",
                "zh-CN": "利雅得"
            },
            "sort": 12,
            "value": "Asia/Riyadh",
            "region": "Asia",
            "enabled": true
        },
        {
            "name": {
                "en-US": "London",
                "zh-CN": "伦敦"
            },
            "sort": 13,
            "value": "Europe/London",
            "region": "Europe",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Paris",
                "zh-CN": "巴黎"
            },
            "sort": 14,
            "value": "Europe/Paris",
            "region": "Europe",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Berlin",
                "zh-CN": "柏林"
            },
            "sort": 15,
            "value": "Europe/Berlin",
            "region": "Europe",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Zurich",
                "zh-CN": "苏黎世"
            },
            "sort": 16,
            "value": "Europe/Zurich",
            "region": "Europe",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Moscow",
                "zh-CN": "莫斯科"
            },
            "sort": 17,
            "value": "Europe/Moscow",
            "region": "Europe",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Istanbul",
                "zh-CN": "伊斯坦布尔"
            },
            "sort": 18,
            "value": "Europe/Istanbul",
            "region": "Europe",
            "enabled": true
        },
        {
            "name": {
                "en-US": "New York",
                "zh-CN": "纽约"
            },
            "sort": 19,
            "value": "America/New_York",
            "region": "Americas",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Chicago",
                "zh-CN": "芝加哥"
            },
            "sort": 20,
            "value": "America/Chicago",
            "region": "Americas",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Denver",
                "zh-CN": "丹佛"
            },
            "sort": 21,
            "value": "America/Denver",
            "region": "Americas",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Los Angeles",
                "zh-CN": "洛杉矶"
            },
            "sort": 22,
            "value": "America/Los_Angeles",
            "region": "Americas",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Toronto",
                "zh-CN": "多伦多"
            },
            "sort": 23,
            "value": "America/Toronto",
            "region": "Americas",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Vancouver",
                "zh-CN": "温哥华"
            },
            "sort": 24,
            "value": "America/Vancouver",
            "region": "Americas",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Mexico City",
                "zh-CN": "墨西哥城"
            },
            "sort": 25,
            "value": "America/Mexico_City",
            "region": "Americas",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Sao Paulo",
                "zh-CN": "圣保罗"
            },
            "sort": 26,
            "value": "America/Sao_Paulo",
            "region": "Americas",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Honolulu",
                "zh-CN": "檀香山"
            },
            "sort": 27,
            "value": "Pacific/Honolulu",
            "region": "Americas",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Sydney",
                "zh-CN": "悉尼"
            },
            "sort": 28,
            "value": "Australia/Sydney",
            "region": "Oceania",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Melbourne",
                "zh-CN": "墨尔本"
            },
            "sort": 29,
            "value": "Australia/Melbourne",
            "region": "Oceania",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Adelaide",
                "zh-CN": "阿德莱德"
            },
            "sort": 30,
            "value": "Australia/Adelaide",
            "region": "Oceania",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Perth",
                "zh-CN": "珀斯"
            },
            "sort": 31,
            "value": "Australia/Perth",
            "region": "Oceania",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Auckland",
                "zh-CN": "奥克兰"
            },
            "sort": 32,
            "value": "Pacific/Auckland",
            "region": "Oceania",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Cairo",
                "zh-CN": "开罗"
            },
            "sort": 33,
            "value": "Africa/Cairo",
            "region": "Africa",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Johannesburg",
                "zh-CN": "约翰内斯堡"
            },
            "sort": 34,
            "value": "Africa/Johannesburg",
            "region": "Africa",
            "enabled": true
        },
        {
            "name": {
                "en-US": "Nairobi",
                "zh-CN": "内罗毕"
            },
            "sort": 35,
            "value": "Africa/Nairobi",
            "region": "Africa",
            "enabled": true
        }
    ]
}$json$::JSONB,
    'IANA timezones with bilingual names, regions, ordering and availability. UTC offsets are calculated at display time.',
    TRUE
);

-- +migrate Down
TRUNCATE TABLE t_dictionary RESTART IDENTITY;
