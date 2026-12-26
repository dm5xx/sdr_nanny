#pragma once
#include <QMainWindow>
#include <functional>
#include <QPlainTextEdit>
#include <QPushButton>
#include <QStackedWidget>

#include "aetherpage.h"
#include "devicespage.h"
#include "engine.h"
#include "mappage.h"
#include "overview.h"
#include "settingspage.h"
#include "updater.h"

class MainWindow : public QMainWindow {
    Q_OBJECT
public:
    explicit MainWindow(const QStringList &args);
    void raiseWindow();
    enum Page { Home, Devices, Map, Aether, Settings, Log };
    void open(int page);
    bool startAgain() const { return again; } // the window has closed for an update

    // Asks yes or no; the tests replace it.
    std::function<bool(const QString &)> ask;
    std::function<void(const QString &)> tell;

protected:
    void closeEvent(QCloseEvent *) override;

private:
    enum After { Nothing, Restart, Quit, Install };
    void start();
    void finish(After what);
    void stopped(QString error);
    void save();
    void showNews();
    void installWhenIdle();
    bool install(); // the engine must have ended
    void lookForAether();
    void loadSettings();

    Engine engine;
    Updater updater;
    QTimer idle;             // looks whether an update may be installed
    QElapsedTimer alone;     // since the last program was connected
    bool again = false;
    bool bad = false;        // the engine ended badly: somebody has to look at the radios first
    QString aether, checked; // versions of AetherSDR: installed, and known to the engine
    QString trouble;         // why an update did not work
    After after = Nothing;
    bool clients = false;
    QJsonArray heard;        // the slices of the last report
    bool sessionEnds = false; // Windows is logging off: do not start the engine again

    QList<QPushButton *> nav;
    QLabel *title;
    Pill *state;
    QStackedWidget *pages;
    Overview *overview;
    DevicesPage *devices;
    MapPage *map;
    AetherPage *pictures;
    QFrame *news;
    QLabel *newsText;
    QPushButton *newsButton;
    SettingsPage *settings;
    QPlainTextEdit *log;
};
