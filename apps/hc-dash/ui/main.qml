import QtQuick 2.5

// Thin shell: the real UI is ui/Dash.qml on disk, so the backend can hot-reload it without a xochitl restart.
Item {
    id: shell
    anchors.fill: parent
    property int generation: 0
    // xochitl caches QML by URL across app runs, so each run needs its own URL.
    readonly property double runStamp: Date.now()
    readonly property string dashFile: "file:///home/root/xovi/exthome/appload/hc-dash/ui/Dash.qml"

    signal close
    function unloading() { if (loader.item) loader.item.unloading() }

    Loader {
        id: loader
        anchors.fill: parent
        source: shell.dashFile + "?r=" + shell.runStamp + "&v=" + shell.generation
        onStatusChanged: if (status === Loader.Error) console.log("HCDASH load error " + source)
    }
    // Without this a broken Dash.qml leaves a white screen with no way out.
    Rectangle {
        anchors.fill: parent
        visible: loader.status === Loader.Error
        color: "white"
        Text {
            id: failText
            anchors.centerIn: parent
            text: "UI failed to load"
            font.pixelSize: 44
            font.bold: true
        }
        Rectangle {
            anchors { top: failText.bottom; topMargin: 40; horizontalCenter: parent.horizontalCenter }
            width: 260
            height: 104
            radius: 12
            border.width: 3
            border.color: "black"
            Text { anchors.centerIn: parent; text: "Close"; font.pixelSize: 34; font.bold: true }
            MouseArea { anchors.fill: parent; onClicked: shell.close() }
        }
    }
    Connections {
        target: loader.item
        ignoreUnknownSignals: true
        function onClose() { shell.close() }
        function onReloadRequested() { shell.generation += 1 }
    }
}
