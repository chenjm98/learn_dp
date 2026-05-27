// ===== 大厅页面逻辑 =====

(function () {
    const wsProtocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    let ws = null;

    // DOM 元素
    const playerNameInput = document.getElementById('playerName');
    const roomNameInput = document.getElementById('roomName');
    const smallBlindInput = document.getElementById('smallBlind');
    const bigBlindInput = document.getElementById('bigBlind');
    const buyInInput = document.getElementById('buyIn');
    const createRoomBtn = document.getElementById('createRoomBtn');
    const joinRoomBtn = document.getElementById('joinRoomBtn');
    const roomIdInput = document.getElementById('roomId');
    const refreshRoomsBtn = document.getElementById('refreshRoomsBtn');
    const roomListDiv = document.getElementById('roomList');

    // 昵称存在 localStorage
    const savedName = localStorage.getItem('dp_playerName');
    if (savedName) {
        playerNameInput.value = savedName;
    }

    // 连接 WebSocket
    function connectWS() {
        ws = new WebSocket(`${wsProtocol}//${location.host}/ws`);

        ws.onopen = () => {
            console.log('WebSocket 已连接');
            listRooms();
        };

        ws.onmessage = (event) => {
            const msg = JSON.parse(event.data);
            handleMessage(msg);
        };

        ws.onclose = () => {
            console.log('WebSocket 断开，3秒后重连...');
            setTimeout(connectWS, 3000);
        };

        ws.onerror = (err) => {
            console.error('WebSocket 错误:', err);
        };
    }

    // 处理消息
    function handleMessage(msg) {
        switch (msg.type) {
            case 'room_created':
            case 'room_joined':
                localStorage.setItem('dp_playerName', playerNameInput.value.trim());
                sessionStorage.setItem('dp_roomId', msg.roomId);
                sessionStorage.setItem('dp_roomName', msg.roomName);
                sessionStorage.setItem('dp_playerName', playerNameInput.value.trim());
                window.location.href = '/game';
                break;
            case 'room_list':
                renderRoomList(msg.rooms || []);
                break;
            case 'error':
                alert(msg.error);
                break;
        }
    }

    // 渲染房间列表
    function renderRoomList(rooms) {
        if (rooms.length === 0) {
            roomListDiv.innerHTML = '<p class="empty-hint">暂无可用房间</p>';
            return;
        }
        roomListDiv.innerHTML = rooms.map(room => `
            <div class="room-item">
                <div class="room-item-info">
                    <span class="room-item-name">${escapeHtml(room.name)}</span>
                    <span class="room-item-detail">
                        ID: ${room.id} | 玩家: ${room.players}/${room.maxPlayers} | 
                        盲注: ${room.smallBlind}/${room.bigBlind} | 买入: ${room.buyIn}
                    </span>
                </div>
                <button class="btn btn-small btn-primary" onclick="joinRoom('${room.id}')">加入</button>
            </div>
        `).join('');
    }

    // 发送消息
    function send(data) {
        if (ws && ws.readyState === WebSocket.OPEN) {
            ws.send(JSON.stringify(data));
        }
    }

    // 列出房间
    function listRooms() {
        send({ type: 'list_rooms' });
    }

    // 创建房间
    createRoomBtn.addEventListener('click', () => {
        const name = playerNameInput.value.trim();
        if (!name) { alert('请输入昵称'); playerNameInput.focus(); return; }
        send({
            type: 'create_room',
            playerName: name,
            roomName: roomNameInput.value.trim() || '快乐扑克',
            smallBlind: parseInt(smallBlindInput.value) || 5,
            bigBlind: parseInt(bigBlindInput.value) || 10,
            buyIn: parseInt(buyInInput.value) || 1000,
        });
    });

    // 加入房间
    joinRoomBtn.addEventListener('click', () => {
        const name = playerNameInput.value.trim();
        const roomId = roomIdInput.value.trim();
        if (!name) { alert('请输入昵称'); playerNameInput.focus(); return; }
        if (!roomId) { alert('请输入房间ID'); roomIdInput.focus(); return; }
        localStorage.setItem('dp_playerName', name);
        sessionStorage.setItem('dp_roomId', roomId);
        sessionStorage.setItem('dp_roomName', '');
        sessionStorage.setItem('dp_playerName', name);
        window.location.href = '/game';
    });

    // 全局加入函数（房间列表里的按钮）
    window.joinRoom = function (roomId) {
        const name = playerNameInput.value.trim();
        if (!name) { alert('请先输入昵称'); playerNameInput.focus(); return; }
        localStorage.setItem('dp_playerName', name);
        sessionStorage.setItem('dp_roomId', roomId);
        sessionStorage.setItem('dp_roomName', '');
        sessionStorage.setItem('dp_playerName', name);
        window.location.href = '/game';
    };

    // 刷新
    refreshRoomsBtn.addEventListener('click', listRooms);

    // 工具函数
    function escapeHtml(str) {
        const div = document.createElement('div');
        div.textContent = str;
        return div.innerHTML;
    }

    // 启动
    connectWS();
})();