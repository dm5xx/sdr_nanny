#include "mainwindow.h"

#include <QApplication>
#include <QClipboard>
#include <QCloseEvent>
#include <QHBoxLayout>
#include <QMessageBox>
#include <QSessionManager>
#include <QSettings>
#include <QShortcut>

#include "theme.h"

static const char *const names[] = {"Übersicht", "Geräte", "Weltkarte", "Einstellungen", "Protokoll"};

MainWindow::MainWindow(const QStringList &args) : engine(args) {
    ask = [this](const QString &text) {
        return QMessageBox::warning(this, "SDR-Nanny", text, QMessageBox::Yes | QMessageBox::No, QMessageBox::No) == QMessageBox::Yes;
    };
    tell = [this](const QString &text) { QMessageBox::critical(this, "SDR-Nanny", text); };
    setWindowTitle("SDR-Nanny");
    setMinimumSize(980, 600);
    resize(1120, 780);

    auto all = new QWidget;
    all->setObjectName("page");
    setCentralWidget(all);
    auto h = new QHBoxLayout(all);
    h->setContentsMargins(0, 0, 0, 0);
    h->setSpacing(0);

    auto side = new QFrame;
    side->setObjectName("side");
    side->setFixedWidth(200);
    auto s = new QVBoxLayout(side);
    s->setContentsMargins(0, 24, 0, 18);
    s->setSpacing(4);
    auto brand = label("SDR-Nanny", "brand");
    brand->setContentsMargins(18, 0, 0, 18);
    s->addWidget(brand);
    for (int i = 0; i <= Log; i++) {
        auto b = new QPushButton(names[i]);
        b->setObjectName("nav");
        b->setCheckable(true);
        b->setAutoExclusive(true);
        s->addWidget(b);
        nav << b;
        connect(b, &QPushButton::clicked, this, [this, i] { open(i); });
        connect(new QShortcut(QKeySequence(Qt::CTRL | Qt::Key(Qt::Key_1 + i)), this), &QShortcut::activated, this, [this, i] { open(i); });
    }
    s->addStretch();
    if (args.contains("-sim")) {
        auto p = new Pill(tr("Simulation ohne Geräte"), Pill::Warning);
        auto row = new QHBoxLayout;
        row->setContentsMargins(14, 0, 0, 6);
        row->addWidget(p);
        row->addStretch();
        s->addLayout(row);
    }
    auto look = new QHBoxLayout;
    look->setContentsMargins(18, 0, 18, 6);
    look->addWidget(label(tr("Dunkles Design"), "small"), 1);
    auto darkMode = new Toggle;
    darkMode->setObjectName("dark");
    darkMode->setAccessibleName(tr("Dunkles Design"));
    darkMode->setChecked(Theme::isDark());
    connect(darkMode, &Toggle::toggled, this, [](bool on) { Theme::setDark(on); });
    look->addWidget(darkMode);
    s->addLayout(look);
    auto version = label({}, "small");
    version->setContentsMargins(18, 0, 0, 0);
    s->addWidget(version);
    h->addWidget(side);

    auto v = new QVBoxLayout;
    v->setSpacing(0);
    h->addLayout(v, 1);
    auto top = new QHBoxLayout;
    top->setContentsMargins(28, 20, 28, 16);
    top->addWidget(title = label({}, "title"), 1);
    top->addWidget(state = new Pill({}, Pill::Warning, true));
    v->addLayout(top);
    pages = new QStackedWidget;
    v->addWidget(pages, 1);

    pages->addWidget(overview = new Overview);
    settings = new SettingsPage;
    pages->addWidget(devices = new DevicesPage(settings));
    pages->addWidget(map = new MapPage);
    pages->addWidget(settings);
    v->addWidget(settings->footer);
    auto logPage = new QWidget;
    auto l = new QVBoxLayout(logPage);
    l->setContentsMargins(28, 4, 28, 24);
    l->setSpacing(12);
    log = new QPlainTextEdit;
    log->setReadOnly(true);
    log->setMaximumBlockCount(5000);
    auto copy = new QPushButton(tr("Alles kopieren"));
    connect(copy, &QPushButton::clicked, this, [this] { QApplication::clipboard()->setText(log->toPlainText()); });
    l->addWidget(log, 1);
    l->addWidget(copy, 0, Qt::AlignRight);
    pages->addWidget(logPage);

    connect(overview, &Overview::gain, &engine, &Engine::setGain);
    connect(overview, &Overview::autoGain, &engine, &Engine::setAutoGain);
    connect(overview, &Overview::drive, &engine, &Engine::setDrive);
    connect(overview, &Overview::audio, &engine, &Engine::setAudio);
    connect(overview, &Overview::repair, this, [this] { open(settings->anyDevice() ? Settings : Devices); });
    connect(devices, &DevicesPage::configure, this, [this](const QString &title) {
        open(Settings);
        settings->openGroup(title);
    });
    connect(map, &MapPage::wanted, &engine, &Engine::directory);
    connect(&engine, &Engine::directoryRead, map, &MapPage::load);
    connect(map, &MapPage::changed, settings, &SettingsPage::put);
    connect(overview, &Overview::restart, this, [this] { finish(Restart); });
    connect(settings, &SettingsPage::save, this, &MainWindow::save);
    connect(settings, &SettingsPage::discard, this, &MainWindow::loadSettings);
    connect(settings, &SettingsPage::changed, this, [this] {
        devices->refresh();
        map->setChosen(settings->get("kiwi"), settings->get("openwebrx"));
        nav[Settings]->setText(tr(names[Settings]) + (settings->changes().isEmpty() ? "" : "  •"));
    });
    connect(&engine, &Engine::logLine, log, &QPlainTextEdit::appendPlainText);
    connect(&engine, &Engine::stopped, this, &MainWindow::stopped);
    connect(&engine, &Engine::state, this, [this](const QJsonObject &info, const QJsonArray &slices) {
        clients = !info["Clients"].toArray().isEmpty();
        overview->show(info, slices);
        if (after == Nothing)
            info["Online"].toBool() ? state->set(tr("Bereit für AetherSDR"), Pill::Good) : state->set(tr("Sucht Empfänger"), Pill::Warning);
    });
    // Windows ends us after this: the radios must be left on receive first.
    connect(qApp, &QGuiApplication::commitDataRequest, this, [this](QSessionManager &) {
        sessionEnds = true;
        engine.stopAndWait();
    }, Qt::DirectConnection);

    QString error;
    const auto d = engine.describe(&error);
    version->setText(tr("Version %1").arg(d["Version"].toString("?")));
    settings->load(d);
    if (!error.isEmpty())
        settings->showError(error);
    restoreGeometry(QSettings(QSettings::defaultFormat(), QSettings::UserScope, "SDR-Nanny", "SDR-Nanny").value("window").toByteArray());
    open(Home);
    start();
}

void MainWindow::raiseWindow() {
    setWindowState(windowState() & ~Qt::WindowMinimized);
    show();
    raise();
    activateWindow();
}

void MainWindow::open(int page) {
    nav[page]->setChecked(true);
    title->setText(tr(names[page]));
    pages->setCurrentIndex(page);
    settings->footer->setVisible(page == Devices || page == Map || page == Settings);
}

void MainWindow::start() {
    after = Nothing;
    overview->clear({});
    settings->setBusy(false);
    state->set(tr("Startet …"), Pill::Warning);
    engine.start();
}

// finish stops the engine and goes on when the devices are left in a safe state.
void MainWindow::finish(After what) {
    if (after == Quit)
        return;
    after = what;
    settings->setBusy(true);
    state->set(what == Quit ? tr("Wird beendet …") : tr("Startet neu …"), Pill::Warning);
    if (engine.running())
        engine.stop();
    else
        stopped({});
}

void MainWindow::stopped(const QString &error) {
    clients = false;
    const After what = after;
    after = Nothing;
    if (sessionEnds)
        return;
    if (what != Nothing && !error.isEmpty())
        tell(error); // the window goes or starts anew, but this must be seen
    if (what == Quit) {
        after = Quit;
        QMetaObject::invokeMethod(this, &QWidget::close, Qt::QueuedConnection); // we may be inside closeEvent
    } else if (what == Restart) {
        start();
    } else {
        overview->clear(error, settings->anyDevice() ? tr("Einstellungen öffnen") : tr("Geräte öffnen"));
        settings->setBusy(false);
        state->set(tr("Angehalten"), Pill::Bad);
        open(Home);
    }
}

void MainWindow::closeEvent(QCloseEvent *e) {
    if (after == Quit && !engine.running()) {
        QSettings(QSettings::defaultFormat(), QSettings::UserScope, "SDR-Nanny", "SDR-Nanny").setValue("window", saveGeometry());
        e->accept();
        return;
    }
    e->ignore();
    if (after == Quit)
        return;
    QStringList why;
    if (!settings->changes().isEmpty())
        why << tr("Die geänderten Einstellungen sind nicht gespeichert.");
    if (clients)
        why << tr("Es ist noch ein Programm verbunden, zum Beispiel AetherSDR.");
    if (why.isEmpty() || ask(why.join('\n') + tr("\n\nTrotzdem beenden?")))
        finish(Quit);
}

void MainWindow::loadSettings() {
    QString error;
    const auto d = engine.describe(&error);
    if (!d["Groups"].toArray().isEmpty()) // else keep the page as it is
        settings->load(d);
    if (!error.isEmpty())
        settings->showError(error);
}

void MainWindow::save() {
    QString error;
    const auto file = engine.describe(&error); // an error in it is what saving may repair
    if (file["Groups"].toArray().isEmpty()) {
        settings->showError(error);
        return;
    }
    if (const auto tx = settings->newTransmitters(file); !tx.isEmpty() &&
        !ask(tr("Senden freigeben für: %1\n\nSind die Empfänger sicher von der Antenne getrennt? Beim ersten Mal nur an der Dummy-Load mit "
                "kleiner Leistung senden.").arg(tx.join(", "))))
        return;
    if (const auto error = engine.save(settings->changes()); !error.isEmpty()) {
        settings->showError(error);
        return;
    }
    loadSettings();
    finish(Restart);
}
