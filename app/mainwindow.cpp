#include "mainwindow.h"

#include <QApplication>
#include <QClipboard>
#include <QCloseEvent>
#include <QHBoxLayout>
#include <QMessageBox>
#include <QSessionManager>
#include <QSettings>
#include <QShortcut>
#include <QVersionNumber>

#include "theme.h"

static const char *const names[] = {"Übersicht", "Geräte", "Weltkarte", "AetherSDR", "Einstellungen", "Protokoll"};

static constexpr int quietTime = 60'000; // ms without a connected program before an update is installed by itself

MainWindow::MainWindow(const QStringList &args) : engine(args), updater(engine.path()) {
    ask = [this](const QString &text) {
        return QMessageBox::warning(this, "SDR-Nanny", text, QMessageBox::Yes | QMessageBox::No, QMessageBox::No) == QMessageBox::Yes;
    };
    tell = [this](const QString &text) { QMessageBox::critical(this, "SDR-Nanny", text); };
    setWindowTitle("SDR-Nanny");
    setMinimumSize(1060, 600);
    resize(1120, 780);

    auto all = new QWidget;
    all->setObjectName("page");
    setCentralWidget(all);
    auto v = new QVBoxLayout(all);
    v->setContentsMargins(0, 0, 0, 0);
    v->setSpacing(0);

    auto header = new QFrame;
    header->setObjectName("header");
    auto h = new QHBoxLayout(header);
    h->setContentsMargins(20, 8, 20, 8);
    h->setSpacing(4);
    h->addWidget(new Logo);
    h->addSpacing(12);
    for (int i = 0; i <= Log; i++) {
        auto b = new QPushButton(names[i]);
        b->setObjectName("nav");
        b->setCheckable(true);
        b->setAutoExclusive(true);
        b->setFocusPolicy(Qt::TabFocus); // underlined only for the keyboard
        h->addWidget(b);
        nav << b;
        connect(b, &QPushButton::clicked, this, [this, i] { open(i); });
        connect(new QShortcut(QKeySequence(Qt::CTRL | Qt::Key(Qt::Key_1 + i)), this), &QShortcut::activated, this, [this, i] { open(i); });
    }
    h->addStretch();
    h->addWidget(state = new Pill({}, Pill::Warning, true));
    v->addWidget(header);

    news = new QFrame;
    news->setObjectName("news");
    auto n = new QHBoxLayout(news);
    n->setContentsMargins(28, 8, 28, 8);
    n->addWidget(newsText = label({}, "warn", true), 1);
    n->addWidget(newsButton = new QPushButton);
    connect(newsButton, &QPushButton::clicked, this, [this] {
        if (!updater.ready())
            updater.fetch();
        else if (!clients || ask(tr("Es ist noch ein Programm verbunden, zum Beispiel AetherSDR.\n\nTrotzdem jetzt einspielen?")))
            finish(Install);
        else
            return;
        newsButton->setEnabled(false);
    });
    v->addWidget(news);
    news->hide();

    auto top = new QHBoxLayout;
    top->setContentsMargins(28, 18, 28, 14);
    top->setSpacing(12);
    top->addWidget(title = label({}, "title"), 1);
    if (args.contains("-sim"))
        top->addWidget(new Pill(tr("Simulation ohne Geräte"), Pill::Warning));
    auto version = label({}, "small");
    top->addWidget(version);
    v->addLayout(top);
    pages = new QStackedWidget;
    v->addWidget(pages, 1);

    pages->addWidget(overview = new Overview);
    settings = new SettingsPage;
    pages->addWidget(devices = new DevicesPage(settings));
    pages->addWidget(map = new MapPage);
    pages->addWidget(pictures = new AetherPage);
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
    connect(overview, &Overview::level, &engine, &Engine::setLevel);
    connect(overview, &Overview::unlock, &engine, &Engine::unlock);
    connect(overview, &Overview::levelled, this, [this](const QString &name, double db) { // kept for the next start; this engine has it already
        const auto key = name.toLower() + "-audio-gain", value = QString::number(db);
        engine.saveLater({{key, value}});
    });
    connect(&engine, &Engine::saved, this, [this](const QJsonObject &changes, const QString &error) {
        for (auto i = changes.begin(); i != changes.end(); ++i)
            if (error.isEmpty())
                settings->keep(i.key(), i.value().toString());
            else
                overview->notKept(i.key().section('-', 0, 0).toUpper(), error);
    });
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
        const bool before = clients;
        clients = !info["Clients"].toArray().isEmpty();
        if (clients && !before)
            lookForAether(); // it may have been updated just now
        if (clients)
            alone.start();
        overview->show(info, slices);
        heard = slices;
        pictures->setUnknown(info["Unknown"].toVariant().toStringList());
        if (after == Nothing)
            info["Online"].toBool() ? state->set(tr("Bereit für AetherSDR"), Pill::Good) : state->set(tr("Sucht Empfänger"), Pill::Warning);
    });
    // Windows ends us after this: the radios must be left on receive first.
    connect(qApp, &QGuiApplication::commitDataRequest, this, [this](QSessionManager &) {
        sessionEnds = true;
        engine.stopAndWait();
        overview->flush();
        engine.settle();
    }, Qt::DirectConnection);

    connect(&updater, &Updater::changed, this, &MainWindow::showNews);
    connect(&updater, &Updater::problem, this, [this](const QString &text) {
        log->appendPlainText(tr("Update: %1").arg(text));
        newsButton->setEnabled(true);
    });
    alone.start();
    idle.setInterval(5000);
    connect(&idle, &QTimer::timeout, this, &MainWindow::installWhenIdle);
    idle.start();

    QString error;
    const auto d = engine.describe(&error);
    checked = d["AetherSDR"].toString();
    version->setText(tr("Version %1").arg(d["Version"].toString("?")));
    settings->load(d);
    pictures->load(d);
    updater.setMode(settings->get("update"));
    lookForAether();
    if (!error.isEmpty())
        settings->showError(error);
    restoreGeometry(QSettings(QSettings::defaultFormat(), QSettings::UserScope, "SDR-Nanny", "SDR-Nanny").value("window").toByteArray());
    open(Home);
    all->setFocus(); // not the first button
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
    // Qt would hand the focus on to the last slider of the new page, and the next key would move it.
    if (auto f = focusWidget(); f && pages->isAncestorOf(f))
        centralWidget()->setFocus();
    if (page == Aether)
        pictures->chooseReceiver(heard);
    pages->setCurrentIndex(page);
    settings->footer->setVisible(page == Devices || page == Map || page == Settings);
}

void MainWindow::start() {
    after = Nothing;
    bad = false;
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
    overview->flush();
    engine.settle(); // the next engine reads the file
    settings->setBusy(true);
    state->set(what == Quit ? tr("Wird beendet …") : what == Install ? tr("Update …") : tr("Startet neu …"), Pill::Warning);
    if (engine.running())
        engine.stop();
    else
        stopped({});
}

void MainWindow::stopped(QString error) { // a copy: start clears the original
    clients = false;
    heard = {};
    const After what = after;
    after = Nothing;
    bad = !error.isEmpty() || bad;
    if (sessionEnds)
        return;
    if (what == Install) { // not after an engine that ended badly: first somebody has to look at the radios
        if (!bad && install()) {
            again = true;
            after = Quit;
            QMetaObject::invokeMethod(this, &QWidget::close, Qt::QueuedConnection);
            return;
        }
        if (bad) { // and not again on its own, or this would go round in circles
            trouble = tr("Das Funkprogramm ist nicht ordentlich zu Ende gegangen.");
            updater.failed();
        }
        start();
        if (!error.isEmpty())
            tell(error);
        return;
    }
    if (what != Nothing && !error.isEmpty())
        tell(error); // the window goes or starts anew, but this must be seen
    if (what == Quit) {
        if (!bad && updater.automatic() && updater.ready() && !updater.given())
            install();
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
    {
        settings->load(d);
        pictures->load(d);
        updater.setMode(settings->get("update"));
        showNews();
    }
    if (!error.isEmpty())
        settings->showError(error);
}

// lookForAether notices that AetherSDR has been updated: then a newer SDR-Nanny may be waiting as well.
void MainWindow::lookForAether() {
    const auto now = Updater::aetherVersion();
    if (now == aether)
        return;
    const bool later = !aether.isEmpty();
    aether = now;
    pictures->setInstalled(aether);
    showNews();
    if (later || QVersionNumber::fromString(aether) > QVersionNumber::fromString(checked))
        updater.look();
}

void MainWindow::showNews() {
    QStringList l;
    QString button;
    if (updater.given()) {
        l << tr("SDR-Nanny %1 ließ sich nicht einspielen: %2 Beim nächsten Start wird es wieder versucht.").arg(updater.version(), trouble);
    } else if (updater.ready()) {
        l << (updater.automatic() ? tr("SDR-Nanny %1 liegt bereit und wird eingespielt, sobald kein Programm mehr verbunden ist, spätestens beim Beenden.") : tr("SDR-Nanny %1 liegt bereit."))
                 .arg(updater.version());
        button = tr("Jetzt einspielen");
    } else if (!updater.version().isEmpty()) {
        l << tr("Es gibt SDR-Nanny %1.").arg(updater.version());
        button = tr("Laden");
    }
    if (!updater.version().isEmpty() && !updater.notes().isEmpty())
        l << updater.notes();
    if (QVersionNumber::fromString(aether) > QVersionNumber::fromString(checked))
        l << tr("AetherSDR %1 ist neuer als das geprüfte %2. Alles Bisherige sollte gehen, neue Funktionen kennt SDR-Nanny erst nach einem Update.").arg(aether, checked);
    newsText->setText(l.join('\n'));
    newsButton->setText(button);
    newsButton->setVisible(!button.isEmpty());
    newsButton->setEnabled(true);
    news->setVisible(!l.isEmpty());
}

// installWhenIdle: nobody is connected, so nobody listens or transmits, and nobody is changing settings.
void MainWindow::installWhenIdle() {
    if (updater.automatic() && updater.ready() && !updater.given() && after == Nothing && engine.running() && !clients && alone.elapsed() > quietTime &&
        settings->changes().isEmpty() && !QApplication::activeModalWidget())
        finish(Install);
}

bool MainWindow::install() {
    const auto o = engine.updateStep("install", 300'000);
    if (o["Ready"].toBool())
        return true;
    trouble = o["Error"].toString();
    log->appendPlainText(tr("Update: %1").arg(trouble));
    updater.failed();
    return false;
}

void MainWindow::save() {
    overview->flush();
    engine.settle();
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
