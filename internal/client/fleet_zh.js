(function () {
  'use strict';
  if (window.__AERO_ZH_I18N__) return;
  window.__AERO_ZH_I18N__ = true;

  var MAP = {
    // Avalon K230 firmware static labels (overview/config/network/log/system/login)
    'Avalon Device': '阿瓦隆矿机',
    'Overview': '概览',
    'Configuration': '配置',
    'Network': '网络',
    'Log': '日志',
    'System': '系统',
    'Password': '密码',
    'Upgrade': '升级',
    'Reboot': '重启',
    'ResetFac': '恢复出厂',
    'Shop': '商城',
    'Support': '技术支持',
    'Documents': '文档',
    'Logout': '退出登录',
    'Login': '登录',
    'Username': '用户名',
    'Status': '状态',
    'Online': '在线',
    'Offline': '离线',
    'Abnormal': '异常',
    'Normal': '正常',
    'Latest reloaded': '最近刷新',
    'latest reloaded': '最近刷新',
    'Mining status': '挖矿状态',
    'Network status': '网络状态',
    'Fan status': '风扇状态',
    'Miner Temperature': '矿机温度',
    'Average Hashrate': '平均算力',
    'Real-time Hashrate': '实时算力',
    'Real-time': '实时',
    'Average': '平均',
    'Accepted': '接受',
    'Rejected': '拒绝',
    'Elapsed': '运行时长',
    'Firmware Version': '固件版本',
    'Firmware Upgrade': '固件升级',
    'Hash 0': '算力板 0',
    'Hash 1': '算力板 1',
    'Hash 2': '算力板 2',
    'Hash 3': '算力板 3',
    'Days': '天',
    'Hrs': '小时',
    'mins': '分钟',
    'secs': '秒',
    'second': '秒',
    'ms': '毫秒',
    'THS': 'TH/s',
    'THs': 'TH/s',
    'W': 'W',
    'Accepted': '接受',
    'Rejected': '拒绝',
    'Pool Config': '矿池配置',
    'Pool 1': '矿池 1',
    'Pool 2': '矿池 2',
    'Pool 3': '矿池 3',
    'Current Pool': '当前矿池',
    'Pool1 Url': '矿池1 地址',
    'Pool1 Worker': '矿池1 矿工',
    'Pool1 Password': '矿池1 密码',
    'Pool2 Url': '矿池2 地址',
    'Pool2 Worker': '矿池2 矿工',
    'Pool2 Password': '矿池2 密码',
    'Pool3 Url': '矿池3 地址',
    'Pool3 Worker': '矿池3 矿工',
    'Pool3 Password': '矿池3 密码',
    'Worker': '矿工名',
    'Worker Name': '矿工名',
    'Pool URL': '矿池地址',
    'Work Mode': '工作模式',
    'Power Mode': '功耗模式',
    'Power Level': '功耗等级',
    'Mode Config': '模式配置',
    'Save': '保存',
    'Confirm': '确认',
    'Network Config': '网络配置',
    'IP': 'IP',
    'IP Address': 'IP 地址',
    'Address': '地址',
    'Subnet Mask': '子网掩码',
    'Mask': '子网掩码',
    'Gateway': '网关',
    'DNS': 'DNS',
    'DNSBak': '备用 DNS',
    'Mac Address': 'MAC 地址',
    'MAC Address': 'MAC 地址',
    'Protocol': '协议',
    'Static': '静态 IP',
    'DHCP': 'DHCP',
    'SSID': 'SSID',
    'Summary': '摘要',
    'Miner Log': '矿机日志',
    'Change Password': '修改密码',
    'New Password': '新密码',
    'Confirm Password': '确认密码',
    'Click here, or drag and drop a software update image file to this area.': '点击此处，或将固件升级文件拖放到此区域。',
    'Updating:': '更新中：',
    'Updating': '更新中',
    'Restarting': '重启中',
    'Idle': '空闲',
    'Fine': '正常',
    'Power': '功耗',
    'Temperature': '温度',
    'Fan Speed': '风扇转速',
    'RPM': '转速',
    'Firmware': '固件',
    'Version': '版本',
    'Model': '型号',
    'Mode': '模式',
    'Pool': '矿池',
    'Pools': '矿池',
    'Settings': '设置',
    'Advanced': '高级设置',
    'Advanced Settings': '高级设置',
    'Dashboard': '仪表盘',
    'Home': '首页',
    'Help': '帮助',
    'Language': '语言',
    'English': '英语',
    'Chinese': '中文',
    'Operation': '操作',
    'Action': '操作',
    'Result': '结果',
    'Uptime': '运行时间',
    'Running Time': '运行时间',
    'Hardware': '硬件',
    'Software': '软件',
    'Time': '时间',
    'Date': '日期',
    'Hostname': '主机名',
    'Chip Temp': '芯片温度',
    'Board Temp': '算力板温度',
    'Inlet Temp': '进水温度',
    'Outlet Temp': '出水温度',
    'Water Temperature': '水温',
    'Miner Status': '矿机状态',
    'Miner Configuration': '矿机配置',
    'Network Configuration': '网络配置',
    'System Upgrade': '系统升级',
    'Restore Factory Settings': '恢复出厂设置',
    'Factory Reset': '恢复出厂设置',
    'Start': '开始',
    'Stop': '停止',
    'Close': '关闭',
    'Cancel': '取消',
    'Apply': '应用',
    'Save & Apply': '保存并应用',
    'Reset': '重置',
    'Refresh': '刷新',
    'Submit': '提交',
    'Continue': '继续',
    'Back': '返回',
    'Next': '下一步',
    'Previous': '上一步',
    'Search': '搜索',
    'Loading...': '加载中...',
    'No data': '暂无数据',
    'Enabled': '已启用',
    'Disabled': '已禁用',
    'Frequency': '频率',
    'Voltage': '电压',
    'Current': '电流',
    'Error': '错误',
    'Warning': '警告',
    'Notice': '提示',
    'Note': '提示',
    'Success': '成功',
    'Successfully': '成功',
    'Successful': '成功',
    'Failed': '失败',
    'Failure': '失败',
    'OK': '确定',
    'Yes': '是',
    'No': '否',
    'Details': '详情',
    'Detail': '详情',
    'Retry': '重试',
    'User': '用户',
    'Account': '账号',
    'Name': '名称',
    'Type': '类型',
    'Value': '数值',
    'Running': '运行中',
    'Stopped': '已停止',
    'Low': '低',
    'High': '高',
    'Sleep': '休眠',
    'Mining': '挖矿中',
    'System Status': '系统状态',
    'Hashrate': '算力',
    'Hashrate (5s)': '实时算力 (5s)',
    'Hashrate(5s)': '实时算力 (5s)',
    'Hashrate (30m)': '平均算力 (30m)',
    'Hashrate(30m)': '平均算力 (30m)',
    'Hashrate (avg)': '平均算力',
    'Hashrate(avg)': '平均算力',
    'Total Hashrate': '总算力',
    'Rejected Rate': '拒绝率',
    'HW Error Rate': '硬件错误率',
    'Last Share Difficulty': '上次份额难度',
    'Last Share Time': '上次份额时间',
    'Best Share': '最佳份额',
    'Active Pools': '活动矿池',
    'Pool Priority': '矿池优先级',
    'URL': '地址',
    'Priority': '优先级',
    'PCB Temp': '算力板温度',
    'Chip Status': '芯片状态',
    'Control Board': '控制板',
    'Hash Board': '算力板',
    'Over Temperature': '温度过高',
    'Low Hashrate': '算力过低',
    'Power Off': '关机',
    'Shutdown': '关机',
    'Kernel Log': '内核日志',
    'System Log': '系统日志',
    'Miner type': '矿机型号',
    'Antminer': '蚂蚁矿机',
    'WhatsMiner': '神马矿机',

    // Avalon JS prompts / dynamic states
    'A file has been added': '已添加文件',
    'Allow only numbers and dot(.)': '仅允许输入数字和小数点(.)',
    'An error occurred, please check the network or data.': '发生错误，请检查网络或数据。',
    'Are you sure you want to logout?': '确定要退出登录吗？',
    'Are you sure you want to reboot?': '确定要重启矿机吗？',
    'Computing monitoring': '正在计算监控数据',
    'Confirm is not null!': '确认密码不能为空！',
    'Content cannot contain commas \',\'': '内容不能包含逗号 \',\'',
    'Factory resetting?': '确定要恢复出厂设置吗？',
    'New Password is not null!': '新密码不能为空！',
    'Only one file can be added.': '只能添加一个文件。',
    'Password and confirm password disagree': '两次输入的密码不一致',
    'Password is null!': '密码不能为空！',
    'Pool configuration options cannot be empty': '矿池配置项不能为空',
    'Program flash timeout': '刷写固件超时',
    'Save successfully, the device needs to be restarted for the changes to take effect.': '保存成功，需重启设备后生效。',
    'Upgrade faild': '升级失败',
    'Upgrade successful. The device is restarting.': '升级成功，设备正在重启。',
    'Upgrade successully ,please reboot device manully': '升级成功，请手动重启设备。',
    'Username is null!': '用户名不能为空！',
    'image file too bigger': '镜像文件过大',
    'send img packet timeout': '发送镜像数据包超时',
    'device reboot...': '设备重启中...',
    'loading linechart...': '正在加载折线图...',
    'loading piechart...': '正在加载饼图...',
    ') second': '）秒后完成',
    'Device will be start up after': '设备将在以下时间后启动'
  };

  var PREFIX = [
    ['Power Level Range: ', '功耗等级范围：'],
    ['Program flash..., will be finished after (', '正在刷写固件，预计将在（'],
    ['Updating: ', '更新中：'],
    ['Updating:', '更新中：'],
    ['get auth err:', '获取登录挑战失败：'],
    ['get auth err', '获取登录挑战失败']
  ];

  var LOW = {};
  for (var k in MAP) {
    if (Object.prototype.hasOwnProperty.call(MAP, k)) LOW[String(k).toLowerCase()] = MAP[k];
  }

  var SKIP_TAGS = { SCRIPT: 1, STYLE: 1, NOSCRIPT: 1, TEXTAREA: 1, CODE: 1, PRE: 1 };

  function translateCore(core) {
    if (!core) return '';
    var lower = core.toLowerCase();
    if (Object.prototype.hasOwnProperty.call(LOW, lower)) return LOW[lower];
    for (var i = 0; i < PREFIX.length; i++) {
      var p = PREFIX[i][0];
      if (lower.indexOf(p.toLowerCase()) === 0) {
        return PREFIX[i][1] + core.slice(p.length);
      }
    }
    return '';
  }

  function translateRaw(raw) {
    if (typeof raw !== 'string' || !raw) return null;
    var lead = raw.match(/^\s*/)[0];
    var trail = raw.match(/\s*$/)[0];
    var core = raw.slice(lead.length, raw.length - trail.length).replace(/\s+/g, ' ');
    if (!core || /[\u4e00-\u9fff]/.test(core)) return null;
    var hit = translateCore(core);
    if (!hit || hit === core) return null;
    return lead + hit + trail;
  }

  function translateTextNode(node) {
    if (!node || node.nodeType !== 3) return;
    var parent = node.parentNode;
    if (parent && parent.nodeType === 1 && SKIP_TAGS[String(parent.tagName || '').toUpperCase()]) return;
    var next = translateRaw(node.nodeValue);
    if (next !== null) node.nodeValue = next;
  }

  function translateAttr(el, name) {
    if (!el || !el.getAttribute) return;
    var val = el.getAttribute(name);
    if (!val) return;
    var next = translateRaw(val);
    if (next !== null) {
      try { el.setAttribute(name, next.trim()); } catch (e) {}
    }
  }

  function translateElement(el) {
    if (!el || el.nodeType !== 1) return;
    var tag = String(el.tagName || '').toUpperCase();
    if (SKIP_TAGS[tag]) return;
    if (tag === 'INPUT') {
      var type = String(el.getAttribute('type') || 'text').toLowerCase();
      if ((type === 'submit' || type === 'button' || type === 'reset') && !el.getAttribute('name')) {
        var v = el.value || el.getAttribute('value');
        var next = translateRaw(v);
        if (next !== null) {
          try {
            el.value = next.trim();
            if (el.getAttribute('value') !== null) el.setAttribute('value', next.trim());
          } catch (e) {}
        }
      }
      translateAttr(el, 'placeholder');
      translateAttr(el, 'title');
      translateAttr(el, 'aria-label');
      return;
    }
    translateAttr(el, 'placeholder');
    translateAttr(el, 'title');
    translateAttr(el, 'aria-label');
  }

  function walk(node) {
    if (!node) return;
    if (node.nodeType === 3) { translateTextNode(node); return; }
    if (node.nodeType !== 1) return;
    var tag = String(node.tagName || '').toUpperCase();
    if (SKIP_TAGS[tag]) return;
    translateElement(node);
    if (!node.childNodes) return;
    for (var i = 0; i < node.childNodes.length; i++) walk(node.childNodes[i]);
  }

  function start() {
    try { if (document.documentElement) document.documentElement.lang = 'zh-CN'; } catch (e) {}
    walk(document.body || document.documentElement);
    if (typeof MutationObserver !== 'undefined' && document.documentElement) {
      try {
        var mo = new MutationObserver(function (mutations) {
          for (var i = 0; i < mutations.length; i++) {
            var m = mutations[i];
            if (m.type === 'characterData') translateTextNode(m.target);
            else if (m.type === 'childList') {
              for (var j = 0; j < m.addedNodes.length; j++) walk(m.addedNodes[j]);
            } else if (m.type === 'attributes') translateElement(m.target);
          }
        });
        mo.observe(document.documentElement, {
          childList: true,
          subtree: true,
          characterData: true,
          attributes: true,
          attributeFilter: ['placeholder', 'title', 'aria-label', 'value']
        });
      } catch (e) {}
    }
  }

  if (document.readyState === 'loading' && typeof document.addEventListener === 'function') {
    document.addEventListener('DOMContentLoaded', start, { once: true });
  } else {
    start();
  }
})();
