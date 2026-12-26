#pragma once
#include <QMainWindow>
#include <functional>
#include <QPlainTextEdit>
#include <QPushButton>
#include <QStackedWidget>

#include "devicespage.h"
#include "engine.h"
#include "mappage.h"
#include "overview.h"
#include "settingspage.h"

class MainWindow : public QMainWindow {
    Q_OBJECT
public:
    explicit MainWindow(const QStringList &args);
    void raiseWindow();
    enum Page { Home, Devices, Map, Settings, Log };
    void open(int page);

    // Asks yes or no; the tests replace it.
    std::function<bool(const QString &)> ask;
    std::function<void(const QString &)> tell;

protected:
    void closeEvent(QCloseEvent *) override;

private:
    enum After { Nothing, Restart, Quit };
    void start();
    void finish(After what);
    void stopped(const QString &error);
    void save();
    void loadSettings();

    Engine engine;
    After after = Nothing;
    bool clients = false;
    bool sessionEnds = false; // Windows is logging off: do not start the engine again

    QList<QPushButton *> nav;
    QLabel *title;
    Pill *state;
    QStackedWidget *pages;
    Overview *overview;
    DevicesPage *devices;
    MapPage *map;
    SettingsPage *settings;
    QPlainTextEdit *log;
};
